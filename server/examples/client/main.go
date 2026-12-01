// Example: consume the flowspace /v1 API with the generated Go client.
//
// The server root passed with -server is the URL that precedes /v1 (for a
// FLOWSPACE_BASE_PATH deployment, include that prefix, e.g.
// http://host/v1/flowspace). This example needs a running server; it is not
// part of the unit-test suite.
//
//	go run ./examples/client -server http://127.0.0.1:8620 -owner acme
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mirasoth/flowspace/pkg/client"
)

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func strPtr(v string) *string { return &v }

func main() {
	server := flag.String("server", envOr("FLOWSPACE_SERVER", "http://127.0.0.1:8620"),
		"server root URL (without a trailing /v1)")
	owner := flag.String("owner", envOr("FLOWSPACE_OWNER", "local"), "X-Owner value")
	flag.Parse()

	root := strings.TrimRight(*server, "/")
	withOwner := func(_ context.Context, req *http.Request) error {
		req.Header.Set("X-Owner", *owner)
		return nil
	}
	c, err := client.NewClientWithResponses(root, client.WithRequestEditorFn(withOwner))
	if err != nil {
		log.Fatalf("build client: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// 1. Identity — the resolved owner is echoed back.
	me, err := c.GetMeWithResponse(ctx)
	if err != nil {
		log.Fatalf("GET /v1/me: %v", err)
	}
	if me.JSON200 == nil {
		log.Fatalf("GET /v1/me: status %d body %s", me.StatusCode(), string(me.Body))
	}
	fmt.Printf("owner: %s\n", me.JSON200.OwnerId)

	// 2. Create a workspace (a caller-chosen id would make this idempotent).
	ws, err := c.CreateWorkspaceWithResponse(ctx, client.CreateWorkspaceJSONRequestBody{
		Name: "sdk-example",
	})
	if err != nil {
		log.Fatalf("POST /v1/workspaces: %v", err)
	}
	if ws.JSON201 == nil {
		log.Fatalf("POST /v1/workspaces: status %d body %s", ws.StatusCode(), string(ws.Body))
	}
	wsID := string(ws.JSON201.Id)
	fmt.Printf("workspace: %s\n", wsID)

	// 3. Upload a file into the shared workspace content tree.
	params := client.UploadFileParams{Path: "notes/hello.txt"}
	up, err := c.UploadFileWithBodyWithResponse(ctx, client.WorkspaceId(wsID), &params,
		"text/plain", strings.NewReader("hello from the Go client"))
	if err != nil {
		log.Fatalf("PUT files/content: %v", err)
	}
	if up.StatusCode() != http.StatusCreated {
		log.Fatalf("PUT files/content: status %d body %s", up.StatusCode(), string(up.Body))
	}
	fmt.Println("uploaded: notes/hello.txt")

	// 4. Open a session, then send one prompt (202 = turn accepted).
	ses, err := c.CreateSessionWithResponse(ctx, client.WorkspaceId(wsID),
		client.CreateSessionJSONRequestBody{Name: strPtr("sdk-demo")})
	if err != nil {
		log.Fatalf("POST sessions: %v", err)
	}
	if ses.JSON201 == nil {
		log.Fatalf("POST sessions: status %d body %s", ses.StatusCode(), string(ses.Body))
	}
	sesID := string(ses.JSON201.Id)
	prompt, err := c.PromptSessionWithResponse(ctx, client.WorkspaceId(wsID),
		client.SessionId(sesID), client.PromptSessionJSONRequestBody{
			Message: "Reply with one short sentence.",
		})
	if err != nil {
		log.Fatalf("POST prompt: %v", err)
	}
	if prompt.StatusCode() != http.StatusAccepted {
		log.Fatalf("POST prompt: status %d body %s", prompt.StatusCode(), string(prompt.Body))
	}
	fmt.Printf("prompt accepted on session %s\n", sesID)

	// 5. SSE is a long-lived stream: use a plain HTTP reader instead of the
	// generated WithResponse helpers (which buffer the whole body).
	if err := printFirstEvents(ctx, root, wsID, sesID, *owner, 8); err != nil {
		log.Printf("event stream: %v", err)
	}
}

func printFirstEvents(ctx context.Context, root, wsID, sesID, owner string, max int) error {
	u := root + "/v1/workspaces/" + url.PathEscape(wsID) +
		"/sessions/" + url.PathEscape(sesID) + "/events"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Owner", owner)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	// Agent/tool payloads can exceed bufio.Scanner's 64 KiB default token.
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for i := 0; i < max && scanner.Scan(); i++ {
		fmt.Println(scanner.Text())
	}
	return scanner.Err()
}
