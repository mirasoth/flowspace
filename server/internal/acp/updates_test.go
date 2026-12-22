package acp

import (
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func clarificationUpdate(uri, mime, text string) acp.SessionUpdate {
	update := acp.UpdateAgentMessage(acp.ContentBlock{
		Resource: &acp.ContentBlockResource{
			Type: "resource",
			Resource: acp.EmbeddedResourceResource{
				TextResourceContents: &acp.TextResourceContents{
					Uri:      uri,
					Text:     text,
					MimeType: &mime,
				},
			},
		},
	})
	return update
}

func TestClarificationFromUpdateReturnsBodyVerbatim(t *testing.T) {
	body := `{"type":"ask_user","version":1,"interrupt_ids":["i1"],"questions":[]}`
	update := clarificationUpdate(ClarificationResourceURIPrefix+"i1", "application/json", body)

	got, ok := ClarificationFromUpdate(&update)
	if !ok {
		t.Fatal("clarification resource not recognized")
	}
	if got != body {
		t.Fatalf("body = %q, want verbatim %q", got, body)
	}
}

func TestClarificationFromUpdateAcceptsMissingMimeType(t *testing.T) {
	update := acp.UpdateAgentMessage(acp.ContentBlock{
		Resource: &acp.ContentBlockResource{
			Type: "resource",
			Resource: acp.EmbeddedResourceResource{
				TextResourceContents: &acp.TextResourceContents{
					Uri:  ClarificationResourceURIPrefix + "i1",
					Text: `{"type":"ask_user"}`,
				},
			},
		},
	})

	if _, ok := ClarificationFromUpdate(&update); !ok {
		t.Fatal("a resource without MIMEType must still be recognized")
	}
}

func TestClarificationFromUpdateRejectsOtherShapes(t *testing.T) {
	cases := map[string]acp.SessionUpdate{
		"text chunk":     acp.UpdateAgentMessageText("plain answer"),
		"thought chunk":  acp.UpdateAgentThoughtText("thinking"),
		"foreign scheme": clarificationUpdate("https://example.com/x", "application/json", "{}"),
		"foreign mime":   clarificationUpdate(ClarificationResourceURIPrefix+"i1", "text/plain", "{}"),
		"blob resource": acp.UpdateAgentMessage(acp.ContentBlock{
			Resource: &acp.ContentBlockResource{
				Type: "resource",
				Resource: acp.EmbeddedResourceResource{
					BlobResourceContents: &acp.BlobResourceContents{
						Uri: ClarificationResourceURIPrefix + "i1",
					},
				},
			},
		}),
		"resource link": acp.UpdateAgentMessage(acp.ContentBlock{
			ResourceLink: &acp.ContentBlockResourceLink{
				Uri: ClarificationResourceURIPrefix + "i1",
			},
		}),
	}

	for name, update := range cases {
		t.Run(name, func(t *testing.T) {
			if body, ok := ClarificationFromUpdate(&update); ok {
				t.Fatalf("recognized as clarification: %q", body)
			}
		})
	}
}

func TestClarificationFromUpdateRejectsNilUpdate(t *testing.T) {
	if _, ok := ClarificationFromUpdate(nil); ok {
		t.Fatal("nil update must not be a clarification")
	}
}

func TestMessageDeltaIgnoresClarificationChunk(t *testing.T) {
	update := clarificationUpdate(ClarificationResourceURIPrefix+"i1", "application/json", `{"type":"ask_user"}`)

	if delta := MessageDeltaFromUpdate(&update); delta != "" {
		t.Fatalf("clarification chunk produced a text delta: %q", delta)
	}
}
