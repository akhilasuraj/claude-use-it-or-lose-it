package main

import (
	"fmt"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// The plugin runs inside the proxy's process but with its own Go runtime, so the proxy cannot
// recover from a panic here: it would take the whole proxy down. Every way into the plugin's
// code therefore goes through guardCall (calls from the proxy) or guard (background work).

// guardCall runs handle and turns a panic into an answer. A pick falls back to the normal
// routing, so a bug here never fails a request; any other call reports an error.
func guardCall(handle func(string, []byte) ([]byte, error), method string, request []byte) (raw []byte, err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		logPanic(method, p)
		if method == pluginabi.MethodSchedulerPick {
			raw, err = okEnvelope(pluginapi.SchedulerPickResponse{Handled: false})
			return
		}
		raw, err = nil, fmt.Errorf("internal error in %s: %v", method, p)
	}()
	return handle(method, request)
}

// guard runs background work and logs a panic instead of letting it end the process.
func guard(what string, work func()) {
	defer func() {
		if p := recover(); p != nil {
			logPanic(what, p)
		}
	}()
	work()
}

func logPanic(where string, p any) {
	hostLog("error", pluginName+": internal error, please report it", map[string]any{"where": where, "error": fmt.Sprint(p)})
}
