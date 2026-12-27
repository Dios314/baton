package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	"alwayson/internal/core"
)

// Require a status field or HTTP prefix. A bare number can be a token
// count, request ID or some other unrelated part of a CLI receipt.
var providerHTTPStatus = regexp.MustCompile(`(?i)\b(?:http(?:/[0-9.]+)?|status(?:[ _-]?code)?|code)["' :=\t]+(401|403|429|502|503|504)\b`)

// Match only CLI diagnostics and provider failure envelopes. Successful
// messages, tool transcripts and arbitrary application errors are not evidence
// of a retryable provider failure. Permanent failures take precedence.
var providerDiagnostics = []struct {
	kind    string
	markers []string
}{
	{core.FailureAuth, []string{
		"not logged in", "unauthorized", "authentication failed", "authentication required",
		"authentication error", "not authenticated", "unauthenticated", "login required",
		"please log in", "please login", "invalid api key", "incorrect api key",
		"invalid authentication", "authentication unsuccessful", "invalid access token",
		"token expired", "token has expired", "invalid grant", "auth required", "auth failed",
		"http 401", "403 forbidden", "http 403", "permission denied",
	}},
	{core.FailureConfig, []string{
		"unknown option", "unexpected argument", "unknown flag", "flag provided but not defined",
		"unrecognized option", "unrecognized arguments", "invalid argument", "invalid value for",
		"unsupported model", "model not supported", "model not found", "unknown model", "invalid model",
		"invalid config", "configuration error", "config error", "error loading config", "failed to load config",
		"unsupported option", "invalid option", "unknown command", "unrecognized subcommand",
		"unsupported reasoning effort", "invalid reasoning effort", "missing api key",
	}},
	{core.FailureQuota, []string{
		"quota exceeded", "exceeded your current quota", "insufficient quota", "quota exhausted",
		"quota has been exhausted", "exceeded your quota", "out of quota", "quota limit exceeded",
		"quota limit reached", "usage limit", "insufficient credits", "exhausted your quota",
		"credit balance is too low", "resource exhausted", "out of credits",
	}},
	{core.FailureRateLimit, []string{
		"rate limit", "rate-limit", "too many requests", "http 429",
	}},
	{core.FailureNetwork, []string{
		"connection refused", "network error", "connection reset", "failed to connect",
		"connect timeout", "connection timeout", "network timeout", "network is unreachable",
		"network unreachable", "connection timed out", "i/o timeout", "dial tcp: lookup",
		"temporary failure in name resolution", "no such host", "tls handshake timeout",
		"econnreset", "econnrefused", "etimedout", "stream disconnected before completion",
		"error sending request for url", "502 bad gateway", "503 service unavailable", "504 gateway timeout",
		"http 502", "http 503", "http 504",
	}},
}

// parseResponse calls diagnostic only for provider error records. It returns
// an ordinary error, so recognize only our exact, fixed messages on that path.
func diagnostic(raw string) string {
	return classifyProvider(raw, nil).Error()
}

func classifyProvider(stderr string, parsed error) *core.ProviderFailure {
	text := strings.ToLower(strings.ReplaceAll(stderr, "_", " "))
	if match := providerHTTPStatus.FindStringSubmatch(text); match != nil {
		text += " http " + match[1]
	}
	for _, group := range providerDiagnostics {
		failure := &core.ProviderFailure{Kind: group.kind}
		if parsed != nil && parsed.Error() == failure.Error() {
			return failure
		}
		for _, marker := range group.markers {
			if strings.Contains(text, marker) {
				return failure
			}
		}
	}
	return &core.ProviderFailure{Kind: core.FailureCLI}
}

func providerExit(name string, execErr, parsed error, stderr string) error {
	failure := classifyProvider(stderr, parsed)
	var exit *exec.ExitError
	if errors.As(execErr, &exit) {
		// Never wrap an ExitError: it can carry raw subprocess output.
		return fmt.Errorf("%s: %w (exit status %d)", name, failure, exit.ExitCode())
	}
	if errors.Is(execErr, os.ErrNotExist) || errors.Is(execErr, os.ErrPermission) || errors.Is(execErr, syscall.ENOEXEC) {
		failure.Kind = core.FailureConfig
	}
	return fmt.Errorf("%s: %w", name, failure)
}
