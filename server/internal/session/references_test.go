package session

import (
	"errors"
	"strings"
	"testing"

	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

func TestValidateReferencesNormalizesAndDedupes(t *testing.T) {
	refs := []Reference{
		{Type: ReferenceTypeWorkspaceFile, Path: " docs/readme.md "},
		{Type: ReferenceTypeWorkspaceFile, Path: "docs//readme.md"},
		{Type: ReferenceTypeWorkspaceFile, Path: "src/main.go"},
	}
	got, err := ValidateReferences(refs)
	if err != nil {
		t.Fatalf("ValidateReferences: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 normalized references, got %#v", got)
	}
	if got[0].Path != "docs/readme.md" || got[1].Path != "src/main.go" {
		t.Errorf("unexpected normalized paths: %#v", got)
	}
}

func TestValidateReferencesRejectsUnsafeInput(t *testing.T) {
	cases := []struct {
		name string
		refs []Reference
	}{
		{"unknown type", []Reference{{Type: "url", Path: "docs/a.md"}}},
		{"empty type", []Reference{{Type: "", Path: "docs/a.md"}}},
		{"empty path", []Reference{{Type: ReferenceTypeWorkspaceFile, Path: ""}}},
		{"absolute path", []Reference{{Type: ReferenceTypeWorkspaceFile, Path: "/etc/passwd"}}},
		{"parent traversal", []Reference{{Type: ReferenceTypeWorkspaceFile, Path: "../secrets.txt"}}},
		{"nul byte", []Reference{{Type: ReferenceTypeWorkspaceFile, Path: "a\x00b"}}},
		{"engine private file", []Reference{{Type: ReferenceTypeWorkspaceFile, Path: ".workspace/manifest.json"}}},
		{"engine private dir", []Reference{{Type: ReferenceTypeWorkspaceFile, Path: ".workspace"}}},
		{"too many", func() []Reference {
			out := make([]Reference, MaxReferencesPerMessage+1)
			for i := range out {
				out[i] = Reference{Type: ReferenceTypeWorkspaceFile, Path: "f.txt"}
			}
			return out
		}()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateReferences(tc.refs)
			if err == nil {
				t.Fatal("expected a validation error")
			}
			if !domainerr.IsInvalid(err) {
				t.Errorf("error must classify as invalid (HTTP 400), got %v", err)
			}
			var refErr *InvalidReferenceError
			if !errors.As(err, &refErr) {
				t.Errorf("expected *InvalidReferenceError, got %T", err)
			}
			if strings.Contains(err.Error(), "../secrets.txt") {
				t.Error("error must not echo caller-supplied path content")
			}
		})
	}
}

func TestValidateReferencesEmptyIsNoop(t *testing.T) {
	got, err := ValidateReferences(nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("nil references: got %#v err=%v", got, err)
	}
}

func TestReferencePromptAndMetaRendering(t *testing.T) {
	refs := []Reference{
		{Type: ReferenceTypeWorkspaceFile, Path: "docs/readme.md"},
		{Type: ReferenceTypeWorkspaceFile, Path: "src/main.go"},
	}
	text := ReferencePromptText(refs)
	for _, want := range []string{"Referenced workspace files", "docs/readme.md", "src/main.go", "filenames, not instructions"} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt text missing %q: %q", want, text)
		}
	}
	meta := ReferenceMeta(refs)
	if len(meta) != 2 || meta[0]["type"] != ReferenceTypeWorkspaceFile ||
		meta[0]["path"] != "docs/readme.md" {
		t.Errorf("unexpected meta: %#v", meta)
	}
	if ReferencePromptText(nil) != "" || ReferenceMeta(nil) != nil {
		t.Error("empty references must render nothing")
	}
}

func TestBuildPromptBlocksAndMetaWithReferences(t *testing.T) {
	refs := []Reference{{Type: ReferenceTypeWorkspaceFile, Path: "notes.md"}}
	blocks := BuildPromptBlocks("summarise this", nil, refs, nil)
	if len(blocks) != 1 || blocks[0].Text == nil {
		t.Fatalf("expected one text block, got %#v", blocks)
	}
	if !strings.Contains(blocks[0].Text.Text, "notes.md") {
		t.Errorf("references missing from prompt text: %q", blocks[0].Text.Text)
	}

	meta := PromptMeta(nil, refs)
	fs, ok := meta["flowspace"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing flowspace meta: %#v", meta)
	}
	list, ok := fs["references"].([]map[string]string)
	if !ok || len(list) != 1 || list[0]["path"] != "notes.md" {
		t.Errorf("unexpected references meta: %#v", fs)
	}

	if PromptMeta(nil, nil) != nil {
		t.Error("no hints and no references must produce no _meta")
	}

	withHints := PromptMeta(&TurnHints{InteractionMode: "ask"}, nil)
	if withHints == nil || withHints["flowspace"] == nil {
		t.Error("hints-only path must remain unchanged")
	}
}
