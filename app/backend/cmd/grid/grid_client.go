package main

import (
	"errors"
	"net/http"
	"time"

	"grid/internal/gridclient"
	"grid/internal/mcp"

	"github.com/spf13/cobra"
)

var (
	gridHTTPClientFn    = func() *http.Client { return nil }
	gridClientTimeoutFn = func() time.Duration { return 0 }
)

func resolveGridClient(cmd *cobra.Command) (*gridclient.Client, error) {
	ctx := cmdContext(cmd)
	var tgt gridclient.Target

	if startedAsMCPToolChild || mcp.IsToolChild(ctx) {
		if cmd != nil && cmd.Flags().Changed(hostFlagName) {
			return nil, usageError(errors.New("--host is not available inside an MCP tool call"))
		}
		tgt = gridclient.Target{
			Source: gridclient.TargetSourceLocal,
			Origin: resolveOrigin(ctx),
		}
	} else {
		hPath, _ := hostsPathFn()
		var err error
		tgt, err = gridclient.ResolveTarget(gridclient.ResolveOptions{
			HostFlag:        commandHostValue(cmd),
			HostFlagChanged: cmd != nil && cmd.Flags().Changed(hostFlagName),
			HostsPath:       hPath,
			LocalOrigin:     resolveOrigin(ctx),
		})
		if err != nil {
			return nil, err
		}
	}

	return gridclient.New(gridclient.Options{
		Target:          tgt,
		HTTPClient:      gridHTTPClientFn(),
		TransportClient: cliTransportClientFn(),
		TLSClientConfig: cliTLSConfigFn(),
		RequestTimeout:  gridClientTimeoutFn(),
	}), nil
}

func wrapGridClientErr(sink outputSink, jsonOn bool, err error) error {
	if err == nil {
		return nil
	}
	var ce *gridclient.ClientError
	if errors.As(err, &ce) {
		code := ce.CLIExitCode()
		envCode := envelopeCodeOperational
		if code == exitUsage {
			envCode = envelopeCodeUsage
		}
		reason := ce.Kind.String()
		if ce.ServerCode != "" {
			reason = ce.ServerCode
		}
		if jsonOn {
			sink.JSONError(envelopeError{
				Code:    envCode,
				Message: ce.Error(),
				Hint:    ce.Remedy,
				Reason:  reason,
			})
		}
		return &exitCodeError{
			code:  code,
			msg:   ce.Error(),
			cause: err,
		}
	}
	if jsonOn {
		sink.JSONError(envelopeError{
			Code:    envelopeCodeForErr(err),
			Message: err.Error(),
		})
	}
	return err
}
