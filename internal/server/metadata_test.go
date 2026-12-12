package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dakotahp/crystal-cove/internal/search"
	"github.com/dakotahp/crystal-cove/internal/vault"
)

// metaServer builds a one-vault server from path/content pairs.
func metaServer(t *testing.T, notes map[string]string) (*Server, *vault.Vault) {
	t.Helper()
	v := vault.New("Personal", t.TempDir())
	for p, content := range notes {
		full := filepath.Join(v.Root(), filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return New([]*vault.Vault{v}, search.New("rg", nil), func() bool { return true }), v
}

func tagged(tags ...string) string {
	doc := "---\ntags:\n"
	for _, tag := range tags {
		doc += "  - " + tag + "\n"
	}
	return doc + "---\n\nbody\n"
}

func TestListTagsCountsAndOrdersByUse(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"Inbox/a.md":   tagged("daily-note", "idea"),
		"Inbox/b.md":   tagged("daily-note"),
		"Areas/c.md":   tagged("daily-note", "upkeep"),
		"Areas/pic.md": "no frontmatter here\n",
	})

	_, res, err := s.listTags(context.Background(), &mcp.CallToolRequest{}, listTagsInput{Vault: "Personal"})
	if err != nil {
		t.Fatal(err)
	}
	if res.NotesScanned != 4 {
		t.Errorf("NotesScanned = %d, want 4", res.NotesScanned)
	}
	if len(res.Tags) != 3 {
		t.Fatalf("Tags = %+v, want three distinct tags", res.Tags)
	}
	if res.Tags[0].Tag != "daily-note" || res.Tags[0].Count != 3 {
		t.Errorf("Tags[0] = %+v, want the most used tag first", res.Tags[0])
	}
}

func TestFindNotesByTagRequiresEveryTag(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"Inbox/a.md": tagged("idea", "agent-work"),
		"Inbox/b.md": tagged("idea"),
	})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{
		Vault: "Personal",
		Tags:  []string{"idea", "agent-work"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 || res.Notes[0].Path != "Inbox/a.md" {
		t.Fatalf("Notes = %+v, want only the note carrying both tags", res.Notes)
	}
	if !slices.Equal(res.Notes[0].Tags, []string{"idea", "agent-work"}) {
		t.Errorf("Tags = %q", res.Notes[0].Tags)
	}
}

func TestFindNotesReturnsAnEmptyTagListNotNull(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"Inbox/a.md": "---\nstatus: active\n---\n\nbody\n"})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{
		Vault: "Personal", Key: "status",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 || res.Notes[0].Tags == nil {
		t.Errorf("Notes = %+v, want an empty tag list so it marshals as []", res.Notes)
	}
}

func TestFindNotesByFrontmatterKeyOnly(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"Inbox/a.md": "---\nstatus: active\n---\n\nbody\n",
		"Inbox/b.md": "---\ntitle: other\n---\n\nbody\n",
	})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{
		Vault: "Personal",
		Key:   "status",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 || res.Notes[0].Path != "Inbox/a.md" {
		t.Errorf("Notes = %+v, want the note carrying the key", res.Notes)
	}
}

func TestFindNotesByFrontmatterKeyAndValue(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"Inbox/a.md": "---\nstatus: active\n---\n\nbody\n",
		"Inbox/b.md": "---\nstatus: done\n---\n\nbody\n",
		"Inbox/c.md": "---\nstatus:\n  - active\n  - urgent\n---\n\nbody\n",
	})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{
		Vault: "Personal",
		Key:   "status",
		Value: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, n := range res.Notes {
		paths = append(paths, n.Path)
	}
	want := []string{"Inbox/a.md", "Inbox/c.md"}
	if !slices.Equal(paths, want) {
		t.Errorf("paths = %q, want %q (a list value counts as a match)", paths, want)
	}
}

func TestFindNotesRequiresAFilter(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"Inbox/a.md": tagged("idea")})

	if _, _, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{Vault: "Personal"}); err == nil {
		t.Error("findNotes accepted a query with no filter")
	}
}

func TestFindNotesPagesWithLimitAndOffset(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"Inbox/a.md": tagged("idea"),
		"Inbox/b.md": tagged("idea"),
		"Inbox/c.md": tagged("idea"),
	})
	ctx := context.Background()

	_, res, err := s.findNotes(ctx, &mcp.CallToolRequest{}, findNotesInput{Tags: []string{"idea"}, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 2 || res.Total != 3 || res.NextOffset != 2 {
		t.Fatalf("Notes = %d, total %d, next %d; want 2, 3, 2", len(res.Notes), res.Total, res.NextOffset)
	}

	_, rest, err := s.findNotes(ctx, &mcp.CallToolRequest{}, findNotesInput{Tags: []string{"idea"}, Limit: 2, Offset: res.NextOffset})
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Notes) != 1 || rest.Notes[0].Path != "Inbox/c.md" || rest.NextOffset != -1 {
		t.Errorf("second page = %+v, want only Inbox/c.md and no next page", rest)
	}

	if _, _, err := s.findNotes(ctx, &mcp.CallToolRequest{}, findNotesInput{Tags: []string{"idea"}, Offset: 4}); err == nil {
		t.Error("offset past the end accepted")
	}
}

func TestFindNotesDefaultsToFiftyNotes(t *testing.T) {
	notes := map[string]string{}
	for i := range DefaultNoteResults + 1 {
		notes[fmt.Sprintf("n%03d.md", i)] = tagged("idea")
	}
	s, _ := metaServer(t, notes)

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{Tags: []string{"idea"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != DefaultNoteResults || res.NextOffset != DefaultNoteResults {
		t.Errorf("%d notes, next %d; want %d and %d", len(res.Notes), res.NextOffset, DefaultNoteResults, DefaultNoteResults)
	}
}

func TestGetFrontmatterReturnsFieldsAndTags(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"Inbox/a.md": "---\nstatus: active\ntags:\n  - idea\n---\n\nbody\n",
		"Inbox/b.md": "plain note\n",
	})

	_, res, err := s.getFrontmatter(context.Background(), &mcp.CallToolRequest{}, noteRef{Vault: "Personal", Path: "Inbox/a.md"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.HasFrontmatter || res.Frontmatter["status"] != "active" {
		t.Errorf("res = %+v", res)
	}
	if !slices.Equal(res.Tags, []string{"idea"}) {
		t.Errorf("Tags = %q", res.Tags)
	}

	_, plain, err := s.getFrontmatter(context.Background(), &mcp.CallToolRequest{}, noteRef{Vault: "Personal", Path: "Inbox/b.md"})
	if err != nil {
		t.Fatal(err)
	}
	if plain.HasFrontmatter || len(plain.Frontmatter) != 0 {
		t.Errorf("plain = %+v, want no fields", plain)
	}
}

func TestUpdateFrontmatterWritesAndLeavesBodyAlone(t *testing.T) {
	s, v := metaServer(t, map[string]string{
		"Inbox/a.md": "---\nstatus: active\ntitle: keep me\n---\n\nbody text\n",
	})

	_, res, err := s.updateFrontmatter(context.Background(), &mcp.CallToolRequest{}, updateFrontmatterInput{
		Vault:  "Personal",
		Path:   "Inbox/a.md",
		Set:    map[string]any{"status": "done"},
		Remove: []string{"title"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Frontmatter.Frontmatter["status"] != "done" {
		t.Errorf("Frontmatter = %+v", res.Frontmatter)
	}
	data, err := v.ReadAll("Inbox/a.md")
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if want := "---\nstatus: done\n---\n\nbody text\n"; got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func notePaths(list *NoteList) []string {
	out := []string{}
	for _, n := range list.Notes {
		out = append(out, n.Path)
	}
	return out
}

func TestFindNotesByTagAndMissingKey(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"a.md": "---\ntags: [inspiration]\nsummary: done\n---\nbody\n",
		"b.md": "---\ntags: [inspiration]\n---\nbody\n",
		"c.md": "---\ntags: [other]\n---\nbody\n",
		"d.md": "no frontmatter #inspiration\n",
	})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{
		Tags: []string{"inspiration"}, MissingKey: "summary",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b.md", "d.md"}; !slices.Equal(notePaths(res), want) {
		t.Errorf("notes = %q, want %q", notePaths(res), want)
	}
}

func TestFindNotesByFolderAndTagCount(t *testing.T) {
	few, many := 0, 2
	s, _ := metaServer(t, map[string]string{
		"Projects/none.md":    "body\n",
		"Projects/two.md":     tagged("a", "b"),
		"Projects/three.md":   tagged("a", "b", "c"),
		"Projects/Old/one.md": tagged("a"),
		"Areas/one.md":        "#solo\n",
		"Resources/one.md":    tagged("x"),
		"Inbox/untagged.md":   "body\n",
	})
	ctx := context.Background()

	_, res, err := s.findNotes(ctx, &mcp.CallToolRequest{}, findNotesInput{
		folderFilter: folderFilter{Folders: []string{"Projects", "Areas/"}, ExcludeFolders: []string{"Projects/Old"}},
		MaxTags:      &many,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Areas/one.md", "Projects/none.md", "Projects/two.md"}; !slices.Equal(notePaths(res), want) {
		t.Errorf("max_tags notes = %q, want %q", notePaths(res), want)
	}

	_, res, err = s.findNotes(ctx, &mcp.CallToolRequest{}, findNotesInput{MaxTags: &few})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Inbox/untagged.md", "Projects/none.md"}; !slices.Equal(notePaths(res), want) {
		t.Errorf("untagged notes = %q, want %q", notePaths(res), want)
	}

	three := 3
	_, res, err = s.findNotes(ctx, &mcp.CallToolRequest{}, findNotesInput{MinTags: &three})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Projects/three.md"}; !slices.Equal(notePaths(res), want) {
		t.Errorf("min_tags notes = %q, want %q", notePaths(res), want)
	}
}

func TestFindNotesListsAFolderAlone(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"Projects/a.md": "a\n", "Other/b.md": "b\n"})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{
		folderFilter: folderFilter{Folders: []string{"Projects"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Projects/a.md"}; !slices.Equal(notePaths(res), want) {
		t.Errorf("notes = %q, want %q", notePaths(res), want)
	}
}

func TestFindNotesReturnsAskedFields(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"a.md": "---\ntags: [x]\nsummary: short\nstatus: active\nsecret: no\n---\nbody\n",
		"b.md": "---\ntags: [x]\n---\nbody\n",
	})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{
		Tags: []string{"x"}, Fields: []string{"summary", "status", "missing"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Notes[0].Fields; len(got) != 2 || got["summary"] != "short" || got["status"] != "active" {
		t.Errorf("fields = %+v, want only the asked fields the note has", got)
	}
	if res.Notes[1].Fields != nil {
		t.Errorf("fields = %+v, want none for a note without them", res.Notes[1].Fields)
	}
}

func TestFindNotesRejectsANegativeTagCount(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"a.md": "a\n"})
	neg := -1
	if _, _, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{MinTags: &neg}); err == nil {
		t.Error("find_notes accepted a negative min_tags")
	}
}

func TestUpdateFrontmatterMergesTags(t *testing.T) {
	s, v := metaServer(t, map[string]string{
		"a.md": "---\ntitle: Plan\ntags: [a, b, draft]\n---\n\nbody #inline\n",
	})

	_, res, err := s.updateFrontmatter(context.Background(), &mcp.CallToolRequest{}, updateFrontmatterInput{
		Path:       "a.md",
		Set:        map[string]any{"status": "active"},
		AddTags:    []string{"b", "#c"},
		RemoveTags: []string{"Draft"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c", "inline"}; !slices.Equal(res.Tags, want) {
		t.Errorf("Tags = %q, want %q", res.Tags, want)
	}
	data, err := v.ReadAll("a.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\ntitle: Plan\ntags: [a, b, c]\nstatus: active\n---\n\nbody #inline\n"; string(data) != want {
		t.Errorf("file = %q, want %q", data, want)
	}
}

func TestUpdateFrontmatterRejectsTagsGivenTwoWays(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"a.md": "---\ntags: [a]\n---\nbody\n"})
	ctx := context.Background()

	for _, in := range []updateFrontmatterInput{
		{Path: "a.md", Set: map[string]any{"tags": []string{"x"}}, AddTags: []string{"b"}},
		{Path: "a.md", Remove: []string{"tags"}, RemoveTags: []string{"a"}},
	} {
		if _, _, err := s.updateFrontmatter(ctx, &mcp.CallToolRequest{}, in); err == nil {
			t.Errorf("updateFrontmatter accepted %+v", in)
		}
	}
}

func TestUpdateFrontmatterReportsATagsFieldItCannotChange(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"a.md": "---\ntags:\n  k: v\n---\nbody\n"})

	_, _, err := s.updateFrontmatter(context.Background(), &mcp.CallToolRequest{}, updateFrontmatterInput{Path: "a.md", AddTags: []string{"b"}})
	if err == nil || !strings.Contains(err.Error(), "a.md") {
		t.Errorf("err = %v, want it to name the note", err)
	}
}

func TestUpdateFrontmatterRejectsAnEmptyChange(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"Inbox/a.md": "---\nstatus: active\n---\n\nbody\n"})

	if _, _, err := s.updateFrontmatter(context.Background(), &mcp.CallToolRequest{}, updateFrontmatterInput{
		Vault: "Personal", Path: "Inbox/a.md",
	}); err == nil {
		t.Error("updateFrontmatter accepted a call that changes nothing")
	}
}

func TestFrontmatterDateSurvivesAReadAndWriteBack(t *testing.T) {
	const doc = "---\ncreated: 2026-06-06\nstatus: active\n---\n\nbody\n"
	s, v := metaServer(t, map[string]string{"a.md": doc})
	ctx := context.Background()

	_, got, err := s.getFrontmatter(ctx, &mcp.CallToolRequest{}, noteRef{Path: "a.md"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Frontmatter["created"] != "2026-06-06" {
		t.Fatalf("created = %#v, want the date as written", got.Frontmatter["created"])
	}

	_, _, err = s.updateFrontmatter(ctx, &mcp.CallToolRequest{}, updateFrontmatterInput{
		Path: "a.md",
		Set:  map[string]any{"created": got.Frontmatter["created"]},
	})
	if err != nil {
		t.Fatal(err)
	}
	if after := readFile(t, v, "a.md"); after != doc {
		t.Errorf("file = %q, want it unchanged %q", after, doc)
	}
}

func TestFindNotesMatchesADateAsWritten(t *testing.T) {
	s, _ := metaServer(t, map[string]string{
		"a.md": "---\ncreated: 2026-06-06\n---\nbody\n",
		"b.md": "---\ncreated: 2026-06-07\n---\nbody\n",
	})

	_, res, err := s.findNotes(context.Background(), &mcp.CallToolRequest{}, findNotesInput{Key: "created", Value: "2026-06-06"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Notes) != 1 || res.Notes[0].Path != "a.md" {
		t.Errorf("notes = %+v, want only a.md", res.Notes)
	}
}
