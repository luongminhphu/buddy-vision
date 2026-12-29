package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	s := mcp.NewServer(&mcp.Implementation{Name: "buddy-vision", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "overview", Description: "x"}, func(ctx context.Context, _ *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, struct{}, error) {
		return nil, struct{}{}, nil
	})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
	http.ListenAndServe("127.0.0.1:18080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := r.Header.Get("Authorization") == "Bearer bvd_TESTKEY"
		f, _ := os.OpenFile(os.Args[1], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		step := ""
		if r.URL.Path == "/mcp/step" {
			step = r.FormValue("x") + fmt.Sprint(r.PostForm)
		}
		fmt.Fprintln(f, step, r.Method, r.URL.Path, "key ok:", ok, r.UserAgent())
		f.Close()
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(401)
			return
		}
		h.ServeHTTP(w, r)
	}))
}
