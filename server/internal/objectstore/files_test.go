package objectstore

import (
	"reflect"
	"testing"
)

func TestBuiltinHiddenDirsIncludeSoothe(t *testing.T) {
	got := NormalizeHiddenDirs(nil)
	want := []string{EngineDir, SootheDir}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("built-in hidden dirs = %#v, want %#v", got, want)
	}
	if SootheDir != ".soothe" {
		t.Errorf("SootheDir must be .soothe, got %q", SootheDir)
	}
}

func TestNormalizeHiddenDirsValidatesConfig(t *testing.T) {
	got := NormalizeHiddenDirs([]string{
		" .private ", ".soothe", ".workspace", "plain", "a/b", "..", ".", "", "..\\x", ".bad\x00name",
	})
	want := []string{EngineDir, SootheDir, ".private"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized = %#v, want %#v", got, want)
	}
}

func TestIsHiddenRelPathCoversEveryDepth(t *testing.T) {
	hidden := NormalizeHiddenDirs([]string{".private"})
	cases := []struct {
		rel  string
		want bool
	}{
		{"", false},
		{".workspace", true},
		{".workspace/manifest.json", true},
		{".soothe", true},
		{".soothe/manifest.json", true},
		{"Papers/.soothe/tool-results/a.json", true},
		{".private/state.json", true},
		{"/.soothe/manifest.json", true},
		{"Papers/2606.12604v1.pdf", false},
		{"soothe-notes.txt", false},
	}
	for _, tc := range cases {
		if got := IsHiddenRelPath(tc.rel, hidden); got != tc.want {
			t.Errorf("IsHiddenRelPath(%q) = %v, want %v", tc.rel, got, tc.want)
		}
	}
}

func TestIsHiddenRelPathHonorsCustomList(t *testing.T) {
	if !IsHiddenRelPath(".custom/x", []string{".custom"}) {
		t.Error("custom hidden dir must match")
	}
	if IsHiddenRelPath(".custom/x", []string{".other"}) {
		t.Error("unrelated dir must not match")
	}
}
