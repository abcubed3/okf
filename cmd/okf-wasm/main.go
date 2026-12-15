//go:build js && wasm

package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/abcubed3/okf/pkg/assembly"
)

func main() {
	js.Global().Set("okfParseAndAssemble", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) < 1 {
			return marshalResponse(ParseResponse{
				OK:     false,
				Engine: "wasm",
				Diagnostics: []Diagnostic{{
					Severity: "error",
					Message:  "okfParseAndAssemble requires a JSON request string argument",
				}},
			})
		}
		return ProcessRequestJSON(args[0].String())
	}))

	js.Global().Set("okfWasmInfo", js.FuncOf(func(_ js.Value, _ []js.Value) any {
		info, _ := json.Marshal(map[string]any{
			"version": BridgeVersion,
			"encodings": []string{
				assembly.EncodingO200kBase,
				assembly.EncodingCl100kBase,
				assembly.EncodingHeuristic,
			},
			"maxInputBytes":    MaxInputBytes,
			"defaultMaxTokens": DefaultMaxTokens,
		})
		return string(info)
	}))

	// Keep the Go WASM runtime alive to serve worker messages.
	select {}
}
