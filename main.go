// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Command github-update-go-agent consumes github-update-go tasks and lands a
// reviewable draft PR bringing a Go repo to the current toolchain +
// dependencies with a green repo gate (design docs/design.md).
//
// This binary is the Kafka entry point — spawned as a K8s Job by
// task/executor with TASK_CONTENT + TASK_ID + PHASE + KAFKA_BROKERS env.
// For local CLI mode (file-based), see cmd/run-task/main.go.
package main

import (
	"context"
	"os"
	"strconv"
	"time"

	agentlib "github.com/bborbe/agent"
	claudelib "github.com/bborbe/agent/claude"
	delivery "github.com/bborbe/agent/delivery"
	"github.com/bborbe/agent/envparse"
	libmetrics "github.com/bborbe/agent/metrics"
	"github.com/bborbe/cqrs/base"
	"github.com/bborbe/errors"
	libkafka "github.com/bborbe/kafka"
	libsentry "github.com/bborbe/sentry"
	"github.com/bborbe/service"
	libtime "github.com/bborbe/time"
	"github.com/bborbe/vault/pkg/domain"
	"github.com/golang/glog"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/push"

	updatepkg "github.com/bborbe/github-update-go-agent/pkg"
	"github.com/bborbe/github-update-go-agent/pkg/factory"
	"github.com/bborbe/github-update-go-agent/pkg/githubapimetrics"
	"github.com/bborbe/github-update-go-agent/pkg/githubauth"
	"github.com/bborbe/github-update-go-agent/pkg/maintainerconfig"
)

// agentName is the identity string used for Prometheus metric grouping and logging.
const agentName = "github-update-go-agent"

// fleetScanTaskType is the task type whose runs must emit a `scanned=` line.
const fleetScanTaskType = "github-fleet-scan"

// fleetScanResultStatus renders a run's status for the no-line error message.
func fleetScanResultStatus(result *agentlib.Result) string {
	if result == nil {
		return "none"
	}
	return string(result.Status)
}

func main() {
	app := &application{}
	os.Exit(service.Main(context.Background(), app, &app.SentryDSN, &app.SentryProxy))
}

type application struct {
	SentryDSN   string `required:"false" arg:"sentry-dsn"   env:"SENTRY_DSN"   usage:"SentryDSN"    display:"length"`
	SentryProxy string `required:"false" arg:"sentry-proxy" env:"SENTRY_PROXY" usage:"Sentry Proxy" display:"length"`

	// Claude Code CLI configuration
	ClaudeConfigDir claudelib.ClaudeConfigDir `required:"false" arg:"claude-config-dir" env:"CLAUDE_CONFIG_DIR" usage:"Claude Code config directory"`

	// Agent directory (contains .claude/ with CLAUDE.md and commands)
	AgentDir claudelib.AgentDir `required:"false" arg:"agent-dir" env:"AGENT_DIR" usage:"Agent directory with .claude/ config" default:"agent"`

	// Task content from agent pipeline
	TaskContent string `required:"true" arg:"task-content" env:"TASK_CONTENT" usage:"Raw task markdown from vault"`

	// Environment variables passed to Claude CLI process (comma-separated KEY=VALUE pairs).
	// Use this for ad-hoc / less-common env vars. The three load-bearing Anthropic provider
	// vars below have dedicated arg slots so they don't have to be packed into this string.
	ClaudeEnvRaw string `required:"false" arg:"claude-env" env:"CLAUDE_ENV" usage:"Comma-separated KEY=VALUE pairs for Claude CLI environment"`

	// Anthropic-compatible provider routing. Setting AnthropicBaseURL + AnthropicAuthToken
	// routes the claude CLI to an alt-provider. AnthropicModel drives both the `--model`
	// CLI flag and the ANTHROPIC_MODEL env var seen by the claude subprocess.
	AnthropicBaseURL   string                `required:"false" arg:"anthropic-base-url"   env:"ANTHROPIC_BASE_URL"   usage:"Anthropic-compatible API base URL"`
	AnthropicAuthToken string                `required:"false" arg:"anthropic-auth-token" env:"ANTHROPIC_AUTH_TOKEN" usage:"Bearer token for ANTHROPIC_BASE_URL"                                  display:"length"`
	AnthropicModel     claudelib.ClaudeModel `required:"false" arg:"anthropic-model"      env:"ANTHROPIC_MODEL"      usage:"Model name; also exposed to the claude subprocess as ANTHROPIC_MODEL"                  default:"sonnet"`

	// Branch for Kafka result delivery
	Branch base.Branch `required:"false" arg:"branch" env:"BRANCH" usage:"branch"`

	// TopicPrefix is an explicit Kafka topic prefix, independent of Branch.
	TopicPrefix base.TopicPrefix `required:"false" arg:"topic-prefix" env:"TOPIC_PREFIX" usage:"Explicit Kafka topic prefix; empty means unprefixed topics"`

	// Phase to run (framework requires explicit phase)
	Phase domain.TaskPhase `required:"false" arg:"phase" env:"PHASE" usage:"Agent phase: planning | execution | ai_review" default:"execution"`

	// GitHub token for authenticated clones + gh CLI calls. Used as the raw
	// fallback credential when GitHub App creds are absent (local
	// cmd/run-task path where the operator exports `gh auth token`).
	GhToken string `required:"false" arg:"gh-token" env:"GH_TOKEN" usage:"GitHub token for clone + PR creation (raw fallback when App creds unset)" display:"length"`

	// PRTarget selects how the agent opens pull requests: draft (default)
	// or ready. Unset behaves exactly as the previous release: drafts only.
	PRTarget string `required:"false" arg:"pr-target" env:"PR_TARGET" usage:"Pull request target at creation: draft (default) | ready"`

	// AutoMergeLabel, when non-empty, is applied to every PR this agent
	// opens (gh pr create --label <value>). It opts the PR into GitHub-native
	// auto-merge — the watcher sees the label and arms EnableAutoMerge, so the
	// PR merges once checks + required reviews are green. Empty (default)
	// adds no label and behaves exactly as the previous release. Never-merge
	// boundary held: the agent only labels; it never calls gh pr merge.
	AutoMergeLabel string `required:"false" arg:"auto-merge-label" env:"AUTO_MERGE_LABEL" usage:"PR label applied at creation to opt into GitHub-native auto-merge (e.g. 'auto-merge'); empty disables"`

	// UpdateScope selects what the update sequence touches: both (default),
	// golang, or deps. The per-task frontmatter `update_scope` field overrides
	// this deployment default. Unset behaves exactly as the previous release.
	UpdateScope string `required:"false" arg:"update-scope" env:"UPDATE_SCOPE" usage:"Update scope: both (default) | golang | deps"`

	// Fleet scan scope (task_type github-fleet-scan).
	Owner         string `required:"false" arg:"owner"          env:"OWNER"          usage:"GitHub owner whose repositories the fleet scan enumerates"`
	RepoAllowlist string `required:"false" arg:"repo-allowlist" env:"REPO_ALLOWLIST" usage:"Comma-separated host/owner/repo allowlist; '*' wildcard, '!' prefix excludes"`
	Stage         string `required:"false" arg:"stage"          env:"STAGE"          usage:"Stage stamped on every task the fleet scan files"`
	// TargetVault is the vault the fleet scan files its tasks into. The controller
	// drops a create-task command that names no vault, so an unset value means the
	// scan runs clean and files nothing — set it wherever the lane files tasks.
	TargetVault string `required:"false" arg:"target-vault"   env:"TARGET_VAULT"   usage:"Vault the fleet scan files its tasks into"`

	// HumanReviewOwner is the GitHub login stamped as the assignee on every record
	// this agent routes into human_review. Empty (the default) disables the stamp,
	// and the controller's chokepoint then clears the agent's assignee — leaving
	// the record owned by nobody while its PR stays open. The deploy supplies the
	// value; the warning in Run names an unset or malformed one at startup.
	HumanReviewOwner string `required:"false" arg:"human-review-owner" env:"HUMAN_REVIEW_OWNER" usage:"GitHub login stamped as assignee on every record routed to human_review; empty disables the stamp"`

	// GitHub App authentication (design § 7.2). When APP_ID, INSTALLATION_ID,
	// and a PEM (file or inline) are all set, the pod mints a short-lived
	// installation access token at startup and forwards it to every git/gh
	// subprocess as GH_TOKEN. The cluster pod sets these (GH_TOKEN is empty
	// there); locally they are absent and the agent falls back to GhToken.
	AppID          int64  `required:"false" arg:"app-id"          env:"APP_ID"          usage:"GitHub App ID (numeric); enables App auth when set with INSTALLATION_ID + PEM"`
	InstallationID int64  `required:"false" arg:"installation-id" env:"INSTALLATION_ID" usage:"GitHub App Installation ID (numeric)"`
	PEMKeyFile     string `required:"false" arg:"pem-key-file"    env:"PEM_KEY_FILE"    usage:"Path to the GitHub App private key (PEM file mounted from k8s Secret)"                 display:"length"`
	PEMKey         string `required:"false" arg:"pem-key"         env:"PEM_KEY"         usage:"GitHub App private key (PEM) as env var content; mutually exclusive with PEM_KEY_FILE" display:"length"`

	// Kafka delivery (optional — only active when TASK_ID is set)
	KafkaBrokers libkafka.Brokers        `required:"false" arg:"kafka-brokers" env:"KAFKA_BROKERS" usage:"Comma separated list of Kafka brokers"`
	TaskID       agentlib.TaskIdentifier `required:"false" arg:"task-id"       env:"TASK_ID"       usage:"Agent task identifier for publishing results back to task controller"`

	PushgatewayURL string `required:"false" arg:"pushgateway-url" env:"PUSHGATEWAY_URL" usage:"Prometheus PushGateway URL"                                                 default:"http://pushgateway:9090"`
	TaskType       string `required:"false" arg:"task-type"       env:"TASK_TYPE"       usage:"Task type label for metric grouping"                                        default:"unknown"`
	ServiceName    string `required:"false" arg:"service-name"    env:"SERVICE_NAME"    usage:"Deployed workload name stamped on the github_api_* counters' service label" default:"github-update-go-agent"`
	Cluster        string `required:"false" arg:"cluster"         env:"CLUSTER"         usage:"Cluster name stamped on the github_api_* counters' cluster label"           default:"nuke"`

	// Version is the image's embedded BUILD_GIT_VERSION (Dockerfile ARG → ENV,
	// set from `git describe` at build time). Logged at startup so the job log
	// stamps which agent version ran — the C4 half of the version-skew guard's
	// SC3 (job log records the agent version).
	Version string `required:"false" arg:"version" env:"BUILD_GIT_VERSION" usage:"Embedded build version (BUILD_GIT_VERSION from the image)"`
}

func (a *application) Run(ctx context.Context, _ libsentry.Client) error {
	prTarget, err := updatepkg.ParsePRTarget(ctx, a.PRTarget)
	if err != nil {
		return err
	}
	updateScope, err := updatepkg.ParseUpdateScope(ctx, a.UpdateScope)
	if err != nil {
		return err
	}
	a.warnHumanReviewOwner()

	registry := prometheus.NewRegistry()
	recorder := githubapimetrics.New(
		registry, a.ServiceName, strconv.FormatInt(a.AppID, 10), a.Cluster,
	)
	githubapimetrics.Set(recorder)
	jobMetrics := libmetrics.NewJobMetrics(registry, libtime.NewCurrentDateTime())
	pusher := newPusher(a.PushgatewayURL, a.TaskType, a.ServiceName, registry)
	defer func() {
		// The pushgateway replaces the group's series on every push, so read the
		// previous group's values back and add them to this run's counters first:
		// the pushed value is then cumulative across runs and increase() counts
		// each run instead of reading a flat series. A failed read-back is logged
		// and the run still pushes its own values.
		if err := githubapimetrics.AccumulatePreviousCounters(
			ctx, nil, a.PushgatewayURL, a.pushGroupLabels(), recorder,
		); err != nil {
			glog.Warningf("accumulate previous github api counters failed: %v", err)
		}
		if err := pusher.PushContext(ctx); err != nil {
			glog.Warningf("prometheus push failed: %v", err)
			return
		}
		glog.V(2).Infof("prometheus push completed")
	}()
	start := libtime.NewCurrentDateTime().Now().Time()

	glog.Infof("github-update-go-agent started phase=%s version=%s", a.Phase, a.Version)

	deliverer, provider, cleanup, err := a.buildRun(ctx, prTarget, updateScope)
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return err
	}
	defer cleanup()

	agent, err := provider.Get(ctx, agentlib.TaskType(a.TaskType))
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return errors.Wrap(ctx, err, "select agent for task_type")
	}

	result, err := agent.Run(ctx, a.Phase, a.TaskContent, deliverer)
	if err != nil {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return errors.Wrap(ctx, err, "agent run failed")
	}
	// A fleet scan that never reached its `scanned=` log line is a silent no-op,
	// and a Job that exits 0 on one is invisible to the missed-night alerting.
	// The scan logs the line on every path that completes — scanned=0 included,
	// which is a legitimate empty population — so a non-Done result is exactly a
	// run that emitted no line. The result is delivered before this point, so the
	// vault record still carries the failure; only the exit code changes.
	if a.TaskType == fleetScanTaskType && !updatepkg.FleetScanEmittedLine(result) {
		jobMetrics.RecordRun(agentlib.AgentStatusFailed)
		jobMetrics.RecordDuration(time.Since(start))
		return errors.Errorf(
			ctx,
			"fleet scan emitted no scanned= line (status=%s)",
			fleetScanResultStatus(result),
		)
	}
	jobMetrics.RecordRun(result.Status)
	jobMetrics.RecordDuration(time.Since(start))
	return agentlib.PrintResult(ctx, result)
}

// createResultDeliverer builds the Kafka-backed result deliverer when
// TASK_ID is set, and the no-op deliverer otherwise. The returned close
// func shuts down the sync producer (no-op when none was created).
// buildChainEmitter wires the build-fix chain-to-updater CreateCommandFunc.
// Returns nil func + nil closer when no brokers are configured (local CLI
// mode — the fixer records a chain_noop instead of publishing).
func (a *application) buildChainEmitter(
	ctx context.Context,
) (updatepkg.CreateCommandFunc, func(), error) {
	if len(a.KafkaBrokers) == 0 {
		return nil, nil, nil
	}
	chainProducer, err := factory.CreateSyncProducer(ctx, a.KafkaBrokers)
	if err != nil {
		return nil, nil, errors.Wrap(ctx, err, "create chain sync producer")
	}
	closer := func() {
		if err := chainProducer.Close(); err != nil {
			glog.Warningf("close chain sync producer failed: %v", err)
		}
	}
	return factory.CreateBuildFixChainEmitter(chainProducer, a.TopicPrefix), closer, nil
}

// buildFleetScanDeps assembles the nightly scan's dependency struct from the
// deployment config and the resolved GitHub token.
func (a *application) buildFleetScanDeps(
	resolvedToken string,
	store updatepkg.ScanTaskStore,
) updatepkg.FleetScanDeps {
	return updatepkg.FleetScanDeps{
		Config: updatepkg.FleetScanConfig{
			Owner:       a.Owner,
			Allowlist:   updatepkg.ParseRepoAllowlist(a.RepoAllowlist),
			Stage:       a.Stage,
			TargetVault: a.TargetVault,
		},
		GhToken:         resolvedToken,
		Lister:          updatepkg.NewGitHubRepoLister(resolvedToken),
		Files:           updatepkg.NewGitHubRepoFileFetcher(resolvedToken),
		Consent:         maintainerconfig.NewHTTPFetcher(resolvedToken),
		GitOps:          factory.CreateGitOps(),
		Gate:            factory.CreateGateRunner(),
		Classifier:      updatepkg.NewOSVIgnoreClassifier(updatepkg.NewOSVHTTPFetcher()),
		CurrentDateTime: libtime.NewCurrentDateTime(),
		Store:           store,
	}
}

// buildScanTaskStore wires the fleet scan's publish path. Returns a nil store
// and a no-op closer when no brokers are configured (local CLI mode — the scan
// logs the intended commands instead of publishing).
func (a *application) buildScanTaskStore(
	ctx context.Context,
) (updatepkg.ScanTaskStore, func(), error) {
	if len(a.KafkaBrokers) == 0 {
		return nil, func() {}, nil
	}
	scanProducer, err := factory.CreateSyncProducer(ctx, a.KafkaBrokers)
	if err != nil {
		return nil, func() {}, errors.Wrap(ctx, err, "create scan sync producer")
	}
	closer := func() {
		if err := scanProducer.Close(); err != nil {
			glog.Warningf("close scan sync producer failed: %v", err)
		}
	}
	return factory.CreateKafkaScanTaskStore(scanProducer, a.TopicPrefix), closer, nil
}

// buildRun wires everything the agent needs to execute one task: the
// credential, the result deliverer, the chain emitter, and the provider.
// Returns the deliverer, provider, and a single cleanup func (closes the
// deliverer's + chain producer's resources). This keeps Run() short and
// owns all boot-time errors at the call site.
func (a *application) buildRun(
	ctx context.Context,
	prTarget updatepkg.PRTarget,
	updateScope updatepkg.UpdateScope,
) (agentlib.ResultDeliverer, agentlib.AgentProvider, func(), error) {
	resolvedToken, err := a.prepareAuth(ctx)
	if err != nil {
		return nil, nil, func() {}, err
	}

	deliverer, closeDeliverer, err := a.createResultDeliverer(ctx)
	if err != nil {
		return nil, nil, func() {}, err
	}

	createCmd, closeChainProducer, err := a.buildChainEmitter(ctx)
	if err != nil {
		return nil, nil, func() {}, err
	}

	scanStore, closeScanStore, err := a.buildScanTaskStore(ctx)
	if err != nil {
		return nil, nil, func() {}, err
	}

	claudeEnv := a.buildClaudeEnv(ctx, resolvedToken)
	// The owner reaches the factory through its own env map and nowhere else, so
	// Create* stays pure composition. Without this line ResolveHumanReviewOwner
	// always resolves empty and the stamp never fires — the exact no-op the
	// sibling agent shipped in #61 and needed a follow-up commit to fix.
	humanReviewEnv := map[string]string{}
	if a.HumanReviewOwner != "" {
		humanReviewEnv[factory.HumanReviewOwnerEnv] = a.HumanReviewOwner
	}
	provider := factory.CreateAgentProvider(
		a.ClaudeConfigDir,
		a.AgentDir,
		a.AnthropicModel,
		resolvedToken,
		claudeEnv,
		factory.CreateGitOps(),
		factory.CreateGhCli(resolvedToken, libtime.NewCurrentDateTime()),
		factory.CreateGateRunner(),
		factory.CreateClaudeProber(a.ClaudeConfigDir),
		prTarget,
		a.AutoMergeLabel,
		updateScope,
		createCmd,
		factory.ResolveHumanReviewOwner(humanReviewEnv),
		a.buildFleetScanDeps(resolvedToken, scanStore),
	)

	cleanup := func() {
		closeDeliverer()
		if closeChainProducer != nil {
			closeChainProducer()
		}
		if closeScanStore != nil {
			closeScanStore()
		}
	}
	return deliverer, provider, cleanup, nil
}

func (a *application) createResultDeliverer(
	ctx context.Context,
) (agentlib.ResultDeliverer, func(), error) {
	if a.TaskID == "" {
		return delivery.NewNoopResultDeliverer(), func() {}, nil
	}
	if len(a.KafkaBrokers) == 0 {
		return nil, func() {}, errors.Errorf(ctx, "KAFKA_BROKERS must be set when TASK_ID is set")
	}
	syncProducer, err := factory.CreateSyncProducer(ctx, a.KafkaBrokers)
	if err != nil {
		return nil, func() {}, errors.Wrap(ctx, err, "create sync producer")
	}
	deliverer := factory.CreateKafkaResultDeliverer(
		syncProducer, a.TopicPrefix, a.TaskID, a.TaskContent,
		libtime.NewCurrentDateTime(),
	)
	return deliverer, func() {
		if err := syncProducer.Close(); err != nil {
			glog.Warningf("close sync producer failed: %v", err)
		}
	}, nil
}

// buildClaudeEnv assembles the Claude CLI subprocess env from the raw env
// pairs plus the Anthropic provider-routing overrides. resolvedToken, when
// non-empty, is threaded in as GH_TOKEN — the ClaudeRunner strips pod env to
// an allowlist, so the token must be passed explicitly (os.Setenv in
// prepareAuth covers other subprocess paths, not the Claude runner).
func (a *application) buildClaudeEnv(ctx context.Context, resolvedToken string) map[string]string {
	claudeEnv := envparse.KeyValuePairs(a.ClaudeEnvRaw)
	if claudeEnv == nil {
		claudeEnv = map[string]string{}
	}
	for k, v := range updatepkg.BuildEnv(
		resolvedToken,
		a.AnthropicBaseURL,
		a.AnthropicAuthToken,
		a.AnthropicModel.String(),
	) {
		select {
		case <-ctx.Done():
			return map[string]string{}
		default:
		}
		claudeEnv[k] = v
	}
	return claudeEnv
}

// prepareAuth resolves the GitHub credential and makes it usable by every
// git/gh subprocess: it exports GH_TOKEN (covering the repo gate targets,
// which inherit os.Environ() for their module fetches) and installs git's
// credential helper via `gh auth setup-git`. Returns the resolved token for
// the GitOps URL injection / gh CLI seam / gh-token preflight wiring.
func (a *application) prepareAuth(ctx context.Context) (string, error) {
	resolvedToken, err := a.resolveAuth(ctx)
	if err != nil {
		return "", err
	}
	// resolvedToken is always non-empty here (resolveAuth errors otherwise), but
	// guard defensively — an empty GH_TOKEN would mislead the gate subprocesses.
	if resolvedToken != "" {
		if err := os.Setenv("GH_TOKEN", resolvedToken); err != nil {
			return "", errors.Wrap(ctx, err, "export GH_TOKEN")
		}
	}
	if err := githubauth.NewGhAuthSetupGit(resolvedToken).Setup(ctx); err != nil {
		return "", errors.Wrap(ctx, err, "gh auth setup-git")
	}
	return resolvedToken, nil
}

// resolveAuth resolves the GitHub credential forwarded to every git/gh
// subprocess. It prefers GitHub App authentication: when APP_ID,
// INSTALLATION_ID, and a PEM (file or inline) are all set, it mints a
// short-lived installation access token via githubauth.Resolve. Otherwise it
// falls back to the raw GH_TOKEN input — the local cmd/run-task path where
// the operator exports `gh auth token`. When neither is configured it
// returns a clear error, since the agent cannot clone or push without a
// credential.
func (a *application) resolveAuth(ctx context.Context) (string, error) {
	mode := githubauth.ResolveAuthMode(a.AppID, a.InstallationID, a.PEMKeyFile, a.PEMKey)
	if mode == githubauth.AuthModeGitHubApp {
		// Startup auth must not be killed by the task's work deadline: mint on a
		// fresh bounded context (keeps ctx values, drops the caller's
		// deadline/cancel) so a near-deadline task can't fail the token mint.
		mintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		iat, err := githubauth.Resolve(mintCtx, githubauth.Config{
			AppID:          a.AppID,
			InstallationID: a.InstallationID,
			PEMKeyFile:     a.PEMKeyFile,
			PEMKey:         a.PEMKey,
		})
		if err != nil {
			return "", errors.Wrap(ctx, err, "resolve github app auth")
		}
		glog.V(2).Infof(
			"github-update-go-agent auth mode=github-app app_id=%d installation_id=%d",
			a.AppID, a.InstallationID,
		)
		return iat, nil
	}
	if a.GhToken != "" {
		glog.V(2).Infof("github-update-go-agent auth mode=gh-token (raw GH_TOKEN fallback)")
		return a.GhToken, nil
	}
	return "", errors.Errorf(
		ctx,
		"github-update-go-agent auth: no credentials configured — set GitHub App creds (APP_ID, INSTALLATION_ID, PEM_KEY_FILE or PEM_KEY) or GH_TOKEN",
	)
}

// warnHumanReviewOwner logs when the owner is unset or malformed. Both disable
// the stamp, so a record this agent routes into human_review loses its owner at
// the controller's chokepoint and lands in no queue at all — a state that is
// invisible from the record itself and only diagnosable from this line.
//
// The message comes from the factory so the pod and cmd/run-task cannot drift:
// an earlier version of this change warned here and not there, while the docs
// promised both.
func (a *application) warnHumanReviewOwner() {
	if warning := factory.HumanReviewOwnerWarning(a.HumanReviewOwner); warning != "" {
		glog.Warning(warning)
	}
}

// newPusher builds the Pushgateway pusher for one run. The job name carries the
// lane's service name: the github_api_* counters already have a `service` label,
// and a `Grouping("service", …)` would collide with it and fail the whole push
// (prometheus pushgateway client: "already contains grouping label service").
// The job name is what separates the four lanes that share this binary, and it
// is the pilot's convention — github-update-go-watcher pushes under its service
// name too.
func newPusher(
	pushgatewayURL, taskType, serviceName string,
	registry *prometheus.Registry,
) *push.Pusher {
	return push.New(pushgatewayURL, libmetrics.BuildJobMetricsName(serviceName)).
		Grouping("agent", agentName).
		Grouping("task_type", taskType).
		Collector(registry)
}

// pushGroupLabels returns the pushgateway grouping labels of this run's group,
// used to read the previous run's counter values back before the push.
func (a *application) pushGroupLabels() map[string]string {
	return map[string]string{
		"job":       libmetrics.BuildJobMetricsName(a.ServiceName),
		"agent":     agentName,
		"task_type": a.TaskType,
	}
}
