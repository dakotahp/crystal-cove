package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dakotahp/crystal-cove/internal/search"
	"github.com/dakotahp/crystal-cove/internal/semantic"
	"github.com/dakotahp/crystal-cove/internal/vault"
)

const (
	tripText = "ferry tickets harbor hotel museum passport luggage train station map breakfast sunset beach market bridge castle " +
		"garden cathedral square bakery tram island lighthouse picnic river valley hiking trail village festival concert theater gallery library cafe terrace fountain monument palace tower"
	packingText = "passport luggage tickets map socks charger raincoat toothbrush"
	tripDraft   = "Archive/Trip draft.md"
)

func pairServer(t *testing.T, notes map[string]string) (*Server, *vault.Vault) {
	t.Helper()
	v := vault.New("Travel", t.TempDir())
	for name, text := range notes {
		write(t, v, name, text+"\n")
	}
	ix := semantic.NewIndex(v, &wordsEmbedder{}, filepath.Join(t.TempDir(), "p.gob"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := ix.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := New([]*vault.Vault{v}, search.New("rg", nil), func() bool { return true })
	s.SetSemantic(map[string]*semantic.Index{"Travel": ix})
	return s, v
}

// travelNotes holds a note, a copy of it that links to it, a note on a near
// subject, and an unrelated note that links to the near one.
func travelNotes() map[string]string {
	return map[string]string{
		"Plans/Trip.md":    tripText,
		tripDraft:          tripText + " [[Trip]]",
		"Plans/Packing.md": packingText,
		"Budget.md":        "savings income expenses rent [[Packing]]",
	}
}

func similarPairs(t *testing.T, s *Server, in similarPairsInput) *SimilarPairsResult {
	t.Helper()
	_, out, err := s.similarPairs(context.Background(), nil, in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func pairNames(out *SimilarPairsResult) []string {
	names := make([]string, len(out.Pairs))
	for i, p := range out.Pairs {
		names[i] = p.A + "|" + p.B
	}
	return names
}

func TestSimilarPairsCopies(t *testing.T) {
	s, _ := pairServer(t, travelNotes())
	out := similarPairs(t, s, similarPairsInput{Kind: "copies"})
	if out.Total != 1 || len(out.Pairs) != 1 || out.NextOffset != -1 || !out.Index.Complete {
		t.Fatalf("out = %+v, want one pair of copies", out)
	}
	p := out.Pairs[0]
	if p.A != tripDraft || p.B != "Plans/Trip.md" || !p.Linked {
		t.Errorf("pair = %+v, want the linked draft and trip", p)
	}
	if !strings.Contains(p.AExcerpt, "ferry") || !strings.Contains(p.BExcerpt, "ferry") {
		t.Errorf("excerpts = %q and %q", p.AExcerpt, p.BExcerpt)
	}
}

func TestSimilarPairsLinks(t *testing.T) {
	s, _ := pairServer(t, travelNotes())
	res, err := testSession(t, s).CallTool(context.Background(), &mcp.CallToolParams{Name: "similar_pairs", Arguments: map[string]any{"kind": "links"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"score"`) {
		t.Errorf("output holds a score: %s", raw)
	}
	var out SimilarPairsResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	got := pairNames(&out)
	if out.Total != 4 || len(got) != 4 || got[0] != "Plans/Packing.md|Plans/Trip.md" {
		t.Errorf("links = %q, want 4 with packing and trip first", got)
	}
	for _, absent := range []string{tripDraft + "|Plans/Trip.md", "Budget.md|Plans/Packing.md"} {
		if slices.Contains(got, absent) {
			t.Errorf("links holds %s", absent)
		}
	}
}

func TestSimilarPairsSeesANewLink(t *testing.T) {
	s, v := pairServer(t, travelNotes())
	similarPairs(t, s, similarPairsInput{Kind: "links"})
	write(t, v, "Plans/Packing.md", packingText+" [[Trip]]\n")
	if got := pairNames(similarPairs(t, s, similarPairsInput{Kind: "links"})); len(got) != 3 || slices.Contains(got, "Plans/Packing.md|Plans/Trip.md") {
		t.Errorf("links = %q, want the newly linked pair gone", got)
	}
}

func TestSimilarPairsFolders(t *testing.T) {
	s, _ := pairServer(t, travelNotes())
	links := func(f folderFilter) []string {
		return pairNames(similarPairs(t, s, similarPairsInput{Kind: "links", Folders: f.Folders, ExcludeFolders: f.ExcludeFolders}))
	}
	archive := []string{"Archive"}
	if got, want := links(folderFilter{Folders: archive}), []string{tripDraft + "|Plans/Packing.md", tripDraft + "|Budget.md"}; !slices.Equal(got, want) {
		t.Errorf("Archive only = %q, want %q", got, want)
	}
	want := []string{"Plans/Packing.md|Plans/Trip.md", "Budget.md|Plans/Trip.md"}
	if got := links(folderFilter{ExcludeFolders: archive}); !slices.Equal(got, want) {
		t.Errorf("without Archive = %q, want %q", got, want)
	}
	if got := links(folderFilter{Folders: []string{"Plans"}, ExcludeFolders: archive}); !slices.Equal(got, want) {
		t.Errorf("Plans without Archive = %q, want %q", got, want)
	}
	plain := similarPairs(t, s, similarPairsInput{Kind: "links", Folders: []string{"Plans"}})
	slash := similarPairs(t, s, similarPairsInput{Kind: "links", Folders: []string{"Plans/"}})
	if !reflect.DeepEqual(plain, slash) {
		t.Errorf("Plans gives %+v, Plans/ gives %+v", plain, slash)
	}
}

func TestSimilarPairsPages(t *testing.T) {
	s, _ := pairServer(t, travelNotes())
	if out := similarPairs(t, s, similarPairsInput{Kind: "links", Limit: 3}); len(out.Pairs) != 3 || out.Total != 4 || out.NextOffset != 3 {
		t.Errorf("first page = %+v", out)
	}
	if out := similarPairs(t, s, similarPairsInput{Kind: "links", Limit: 3, Offset: 3}); len(out.Pairs) != 1 || out.NextOffset != -1 {
		t.Errorf("last page = %+v", out)
	}
	if _, _, err := s.similarPairs(context.Background(), nil, similarPairsInput{Kind: "links", Offset: 99}); err == nil {
		t.Error("offset past the end accepted")
	}
}

func TestSimilarPairsLeavesOutDeletedNotes(t *testing.T) {
	s, v := pairServer(t, travelNotes())
	if err := os.Remove(filepath.Join(v.Root(), filepath.FromSlash(tripDraft))); err != nil {
		t.Fatal(err)
	}
	if out := similarPairs(t, s, similarPairsInput{Kind: "copies"}); out.Total != 0 {
		t.Errorf("copies = %+v, want none after the draft was deleted", out.Pairs)
	}
}

func TestSimilarPairsWithNothingToPair(t *testing.T) {
	s, _ := pairServer(t, map[string]string{"Alone.md": tripText})
	raw, err := json.Marshal(similarPairs(t, s, similarPairsInput{Kind: "links"}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"pairs":[]`) {
		t.Errorf("result = %s, want an empty list of pairs", raw)
	}
}

func TestSimilarPairsWithBrokenFrontmatter(t *testing.T) {
	notes := travelNotes()
	notes["Broken.md"] = "---\ntags: [\n---\nsocks charger"
	s, _ := pairServer(t, notes)
	for _, kind := range []string{"links", "copies"} {
		if out := similarPairs(t, s, similarPairsInput{Kind: kind}); out.Total == 0 {
			t.Errorf("no %s", kind)
		}
	}
}

func TestSimilarPairsErrors(t *testing.T) {
	v := vault.New("Travel", t.TempDir())
	write(t, v, "a.md", "text\n")
	ix := semantic.NewIndex(v, &wordsEmbedder{}, filepath.Join(t.TempDir(), "p.gob"), slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := New([]*vault.Vault{v}, search.New("rg", nil), func() bool { return true })
	s.SetSemantic(map[string]*semantic.Index{"Travel": ix})
	ctx := context.Background()
	if _, _, err := s.similarPairs(ctx, nil, similarPairsInput{Kind: "links"}); err == nil || !strings.Contains(err.Error(), "still being built") {
		t.Errorf("err = %v, want a hint that the index is building", err)
	}
	if _, _, err := s.similarPairs(ctx, nil, similarPairsInput{Vault: "Nope", Kind: "links"}); err == nil {
		t.Error("unknown vault accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.similarPairs(cancelled, nil, similarPairsInput{Kind: "links"}); err == nil {
		t.Error("a cancelled call succeeded")
	}
}

func TestSimilarPairsRejectsABadKind(t *testing.T) {
	s, _ := pairServer(t, travelNotes())
	session := testSession(t, s)
	for _, args := range []map[string]any{{"kind": "both"}, {}} {
		if msg := toolError(t, session, "similar_pairs", args); !strings.Contains(msg, "kind") {
			t.Errorf("error for %v = %q, want it to name kind", args, msg)
		}
	}
}

func TestScopeKeyIsTheSameHoweverFoldersAreWritten(t *testing.T) {
	want := scopeKey(folderFilter{Folders: []string{"Plans", "Notes"}, ExcludeFolders: []string{"Archive"}})
	if got := scopeKey(folderFilter{Folders: []string{"Notes/", "/Plans/"}, ExcludeFolders: []string{"Archive/"}}); got != want {
		t.Errorf("scopeKey = %q, want %q", got, want)
	}
}

func TestSimilarPairsDescribesItsFolderRule(t *testing.T) {
	s, _ := pairServer(t, travelNotes())
	for _, tool := range listedTools(t, s) {
		if tool.Name != "similar_pairs" {
			continue
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "only notes inside") || !strings.Contains(string(raw), "at least one note") {
			t.Errorf("schema = %s, want folders to say that one note of the pair is enough", raw)
		}
		return
	}
	t.Error("similar_pairs is not listed")
}
