package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"grid/internal/gridclient"
	"grid/internal/hosts"
	"grid/internal/mcp"
	"grid/internal/mcpclient"
	"grid/internal/portpolicy"
)

type mcpHostKind int

const (
	mcpHostLocal mcpHostKind = iota
	mcpHostURL
	mcpHostDirect
)

type mcpHost struct {
	endpoint     string
	canonicalURL string
	hostID       string
	kind         mcpHostKind
	hostName     string
}

func resolveMCPHost(ctx context.Context, raw string, supplied bool) (mcpHost, error) {
	if !supplied {
		return mcpHost{endpoint: resolveOrigin(ctx) + mcp.HTTPRoutePath, kind: mcpHostLocal}, nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return mcpHost{}, usageError(errors.New("mcp: --host cannot be empty"))
	}
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, "/?#") || hosts.IsTsnetOrigin("https://"+raw) {
		host := mcpHost{kind: mcpHostURL}
		candidate := raw
		if !strings.Contains(raw, "://") && !strings.ContainsAny(raw, "/?#") {
			candidate = "https://" + raw
		}
		u := parseMCPURL(candidate)
		if u == nil {
			return host, usageError(errors.New("mcp: --host needs an https:// remote URL (or loopback http:// URL) with no credentials"))
		}
		origin, err := hosts.NormalizeTargetOrigin(u.Scheme + "://" + u.Host)
		if err != nil {
			return host, usageError(fmt.Errorf("mcp: %w", err))
		}
		if u.EscapedPath() == "" || u.EscapedPath() == "/" {
			u.Path = mcp.HTTPRoutePath
		}
		host.endpoint = u.String()
		if hPath, herr := hostsPathFn(); herr == nil {
			if hf, lerr := hosts.Load(hPath); lerr == nil {
				if h := hf.FindByURL(origin); h != nil {
					host.hostID = h.HostID
					host.hostName = hf.DisplayName(*h)
				}
			}
		}
		return host, nil
	}
	return resolveMCPNamedHost(raw)
}

func parseMCPURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil
	}
	return u
}

func resolveMCPNamedHost(raw string) (mcpHost, error) {
	hPath, err := hostsPathFn()
	if err != nil {
		return mcpHost{kind: mcpHostDirect}, err
	}
	hStore, err := hosts.Load(hPath)
	if err != nil {
		return mcpHost{kind: mcpHostDirect}, err
	}
	h, rerr := hStore.ResolveVerified(raw)
	if rerr == nil && h != nil {
		return mcpHost{
			endpoint: h.URL + mcp.HTTPRoutePath,
			hostID:   h.HostID,
			kind:     mcpHostDirect,
			hostName: hStore.DisplayName(*h),
		}, nil
	}
	if errors.Is(rerr, hosts.ErrAmbiguousHost) || errors.Is(rerr, hosts.ErrUnverifiedHost) {
		return mcpHost{kind: mcpHostDirect}, usageError(fmt.Errorf("mcp: %w", rerr))
	}

	return mcpHost{kind: mcpHostDirect}, usageError(fmt.Errorf("mcp: unknown host %q — %s; or pass a full https:// URL such as %s", raw, registeredHostsSummary(hStore), mcpExampleURL(raw)))
}

func registeredHostsSummary(hStore hosts.File) string {
	names := make([]string, 0, len(hStore.Hosts))
	for _, h := range hStore.Hosts {
		label := hStore.DisplayName(h)
		if h.HostID != "" {
			names = append(names, fmt.Sprintf("%s (%s)", label, h.HostID))
		} else {
			names = append(names, fmt.Sprintf("%s (unverified)", h.URL))
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return "no hosts are registered"
	}
	return "registered hosts: " + strings.Join(names, ", ")
}

// mcpExampleURL turns a rejected bare host into the URL form --host accepts.
func mcpExampleURL(raw string) string {
	example := "https://" + raw
	if !strings.Contains(raw, ".") && !strings.Contains(raw, ":") {
		example = fmt.Sprintf("https://%s.tail1234.ts.net", raw)
	}
	if parseMCPURL(example) != nil {
		return example
	}
	return fmt.Sprintf("http://127.0.0.1:%d", portpolicy.DaemonDefault)
}

func mcpHostError(host mcpHost, err error) envelopeError {
	doc := envelopeError{Code: envelopeCodeForErr(err), Message: err.Error()}
	if host.kind == mcpHostDirect && doc.Code == envelopeCodeUsage {
		doc.Hint = "grid hosts list"
	}
	return doc
}

const mcpEndpointHint = "grid url --mcp on that machine prints its endpoint"

func mcpClientError(host mcpHost, rawHost string, err error) envelopeError {
	var unreachable *mcpclient.UnreachableError
	var timeout *mcpclient.TimeoutError
	var unknown *mcpclient.UnknownToolError
	var protocol *mcpclient.ProtocolError
	doc := envelopeError{Code: envelopeCodeOperational}
	switch {
	case errors.As(err, &unreachable):
		cause := unreachable.Err
		var urlErr *url.Error
		if errors.As(cause, &urlErr) {
			cause = urlErr.Err
		}
		origin := strings.TrimSuffix(unreachable.Endpoint, mcp.HTTPRoutePath)
		label := host.hostName
		if label == "" {
			label = origin
		}
		if _, code, msg, remedy, ok := gridclient.FormatTransportError(cause, label, origin); ok {
			doc.Message = msg
			doc.Hint = remedy
			doc.Reason = code
			return doc
		}
		doc.Message = fmt.Sprintf("mcp: no answer from %s (%v)", unreachable.Endpoint, cause)
		doc.Hint = mcpUnreachableHint(host)
		doc.Reason = "unreachable"
	case errors.As(err, &timeout):
		tool := timeout.Tool
		if tool == "" {
			tool = "tools/list"
		}
		doc.Message = fmt.Sprintf("mcp: %s on %s did not answer within %s", tool, timeout.Endpoint, timeout.After)
		doc.Reason = "timeout"
	case errors.As(err, &unknown):
		doc.Code = envelopeCodeUsage
		doc.Message = unknown.Message
		doc.Hint = "grid mcp tools"
		if rawHost != "" {
			doc.Hint += " --host " + rawHost
		}
	case errors.As(err, &protocol):
		doc.Message = fmt.Sprintf("mcp: %s did not answer as an MCP server: %v", protocol.Endpoint, protocol.Err)
		doc.Hint = mcpEndpointHint
	default:
		doc.Message = err.Error()
	}
	return doc
}

func mcpUnreachableHint(host mcpHost) string {
	switch host.kind {
	case mcpHostDirect:
		return "check that the host is online and reachable (grid hosts check " + host.hostName + ")"
	case mcpHostURL:
		return "check the address, and that gridd/grid serve is running there (" + mcpEndpointHint + ")"
	case mcpHostLocal:
		return "is gridd running? (grid daemon status)"
	}
	return ""
}

func writeMCPError(sink outputSink, jsonOutput bool, doc envelopeError) error {
	message := doc.Message
	if jsonOutput {
		sink.JSONError(doc)
	} else if doc.Hint != "" {
		message += "\nHint: " + doc.Hint
	}
	if doc.Code == envelopeCodeUsage {
		return &exitCodeError{code: exitUsage, msg: message}
	}
	// Remote messages can start with a Cobra usage prefix. The envelope code
	// already classifies them, so do not infer an exit code from their text.
	return &exitCodeError{code: 1, msg: message}
}
