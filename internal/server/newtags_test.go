package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dakotahp/crystal-cove/internal/vault"
)

var tagVault = map[string]string{
	"A.md":      "---\ntags: [productivity, recipes]\n---\n",
	"B.md":      "---\ntags: [productivity]\n---\n#project/alpha\n",
	"C.md":      "#Writing and #books\n",
	"D.md":      "#productivity\n",
	"Mine.md":   "---\ntags: [solo]\n---\nbody\n",
	"Plain.md":  "no tags\n",
	"Broken.md": "---\ntags: [unclosed\n---\n",
}

func TestCreateNoteReportsTagsNoOtherNoteUses(t *testing.T) {
	s, _ := metaServer(t, tagVault)
	_, out, err := s.createNote(context.Background(), nil, writeNoteInput{
		Path:    "New.md",
		Content: "---\ntags: [productivity-tips, Recipes]\n---\nRead #book soon. #zzz\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []NewTag{
		{Tag: "productivity-tips", Similar: []TagCount{{Tag: "productivity", Count: 3}}},
		{Tag: "book", Similar: []TagCount{{Tag: "books", Count: 1}}},
		{Tag: "zzz", Similar: []TagCount{}},
	}
	if !reflect.DeepEqual(out.NewTags, want) {
		t.Errorf("new_tags = %+v, want %+v", out.NewTags, want)
	}
}

func TestWritesReportOnlyTagsTheyAdded(t *testing.T) {
	s, _ := metaServer(t, tagVault)
	ctx := context.Background()

	_, edited, err := s.editNote(ctx, nil, editNoteInput{Path: "Mine.md", Edits: []vault.Replacement{{Find: "body", Replace: "body #fresh"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := tagNames(edited.NewTags); !reflect.DeepEqual(got, []string{"fresh"}) {
		t.Errorf("edit_note new_tags = %v, want only the added tag, not solo which the note had", got)
	}

	_, appended, err := s.appendNote(ctx, nil, writeNoteInput{Path: "Mine.md", Content: "more text"})
	if err != nil {
		t.Fatal(err)
	}
	if appended.NewTags != nil {
		t.Errorf("append_note without a new tag reported %+v", appended.NewTags)
	}

	_, appended, err = s.appendNote(ctx, nil, writeNoteInput{Path: "Fresh.md", Content: "#PRODUCTIVITY #Fresh #other"})
	if err != nil {
		t.Fatal(err)
	}
	if got := tagNames(appended.NewTags); !reflect.DeepEqual(got, []string{"other"}) {
		t.Errorf("append_note new_tags = %v, want tags compared without case, and fresh counted as used by Mine.md", got)
	}
}

func TestUpdateFrontmatterReportsAddedTags(t *testing.T) {
	s, _ := metaServer(t, tagVault)
	_, out, err := s.updateFrontmatter(context.Background(), nil, updateFrontmatterInput{Path: "Mine.md", AddTags: []string{"recipe", "solo"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []NewTag{{Tag: "recipe", Similar: []TagCount{{Tag: "recipes", Count: 1}}}}
	if !reflect.DeepEqual(out.NewTags, want) {
		t.Errorf("new_tags = %+v, want %+v", out.NewTags, want)
	}
}

func TestEditSectionReportsAddedTags(t *testing.T) {
	s, _ := metaServer(t, map[string]string{"N.md": "# Log\n", "Other.md": "#projects\n"})
	_, out, err := s.editSection(context.Background(), nil, editSectionInput{Path: "N.md", HeadingPath: []string{"Log"}, Mode: "append", Content: "#project"})
	if err != nil {
		t.Fatal(err)
	}
	want := []NewTag{{Tag: "project", Similar: []TagCount{{Tag: "projects", Count: 1}}}}
	if !reflect.DeepEqual(out.NewTags, want) {
		t.Errorf("new_tags = %+v, want %+v", out.NewTags, want)
	}
}

func TestDailyNoteWritesReportAddedTags(t *testing.T) {
	s, _ := dailyServer(t, map[string]string{"Other.md": "#errands\n"})
	ctx := context.Background()
	_, out, err := s.appendDailyNote(ctx, nil, writeDailyNoteInput{Content: "milk #errand"})
	if err != nil {
		t.Fatal(err)
	}
	if got := tagNames(out.NewTags); !reflect.DeepEqual(got, []string{"errand"}) {
		t.Errorf("append_daily_note new_tags = %v", got)
	}
	_, out, err = s.prependDailyNote(ctx, nil, writeDailyNoteInput{Content: "#errands #errand"})
	if err != nil {
		t.Fatal(err)
	}
	if out.NewTags != nil {
		t.Errorf("prepend_daily_note reported %+v, want nothing: one tag is used elsewhere, the other the note already had", out.NewTags)
	}
}

func TestNewTagsOverMCP(t *testing.T) {
	s := rankServer(t, map[string]string{"A.md": "#design\n"})
	session := testSession(t, s)
	ctx := context.Background()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "create_note", Arguments: map[string]any{"path": "B.md", "content": "#designs\n"}})
	if err != nil || res.IsError {
		t.Fatalf("create_note: %v %+v", err, res)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var created struct {
		NewTags []NewTag `json:"new_tags"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	if want := []NewTag{{Tag: "designs", Similar: []TagCount{{Tag: "design", Count: 1}}}}; !reflect.DeepEqual(created.NewTags, want) {
		t.Errorf("create_note result = %s, want new_tags %+v", raw, want)
	}

	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "get_frontmatter", Arguments: map[string]any{"path": "B.md"}})
	if err != nil || res.IsError {
		t.Fatalf("get_frontmatter: %v %+v", err, res)
	}
	raw, _ = json.Marshal(res.StructuredContent)
	if strings.Contains(string(raw), "new_tags") {
		t.Errorf("get_frontmatter result = %s, want no new_tags", raw)
	}
}

func TestSimilarTagsRanksCloseNames(t *testing.T) {
	used := map[string]tagUse{}
	for tag, count := range map[string]int{
		"to_read": 1, "writing": 9, "project/beta": 4, "projects": 2, "ai": 7, "ui": 3,
		"read": 5, "meeting-notes": 6, "productivity": 3, "recipes": 2, "a": 1, "b": 1, "c": 1, "club-news": 2,
	} {
		used[foldTag(tag)] = tagUse{tag: tag, count: count}
	}
	cases := []struct {
		tag  string
		want []string
	}{
		{"to-read", []string{"to_read", "read"}},
		{"writting", []string{"writing"}},
		{"project/alpha", []string{"project/beta", "projects"}},
		{"meetings", []string{"meeting-notes"}},
		{"ux", nil},
		{"ai-tools", []string{"ai"}},
		{"zzz", nil},
		{"BookClub", []string{"club-news"}},
	}
	for _, c := range cases {
		got := []string{}
		for _, tc := range similarTags(c.tag, used) {
			got = append(got, tc.Tag)
		}
		if c.want == nil {
			c.want = []string{}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("similarTags(%q) = %v, want %v", c.tag, got, c.want)
		}
	}
}

func TestSimilarTagsKeepsTheClosestFive(t *testing.T) {
	used := map[string]tagUse{}
	for i, tag := range []string{"plan1", "plan2", "plan3", "plan4", "plan5", "plan6", "plans"} {
		used[foldTag(tag)] = tagUse{tag: tag, count: i + 1}
	}
	got := similarTags("plan", used)
	if len(got) != maxSimilarTags || got[0].Tag != "plans" {
		t.Errorf("similarTags = %+v, want %d, most used first among equally close", got, maxSimilarTags)
	}
}

func TestNoteTagsIgnoresANoteThatCannotBeRead(t *testing.T) {
	_, v := metaServer(t, map[string]string{"A.md": "#a\n", "Broken.md": "---\ntags: [unclosed\n---\n"})
	if got := noteTags(v, "Missing.md"); got != nil {
		t.Errorf("noteTags of a missing note = %v", got)
	}
	if got := noteTags(v, "../outside.md"); got != nil {
		t.Errorf("noteTags outside the vault = %v", got)
	}
	if got := noteTags(v, "Broken.md"); got != nil {
		t.Errorf("noteTags of a note whose frontmatter does not parse = %v", got)
	}
}

func TestAWriteSucceedsWhenTheTagScanFails(t *testing.T) {
	s, v := metaServer(t, map[string]string{"Locked.md": "#x\n"})
	locked := filepath.Join(v.Root(), "Locked.md")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })
	_, out, err := s.createNote(context.Background(), nil, writeNoteInput{Path: "New.md", Content: "#y\n"})
	if err != nil {
		t.Fatalf("create_note failed because the tag scan could not read a note: %v", err)
	}
	if out.NewTags != nil {
		t.Errorf("new_tags = %+v, want nothing when the scan fails", out.NewTags)
	}
}

func tagNames(tags []NewTag) []string {
	var names []string
	for _, t := range tags {
		names = append(names, t.Tag)
	}
	return names
}
