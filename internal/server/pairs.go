package server

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dakotahp/crystal-cove/internal/notes"
	"github.com/dakotahp/crystal-cove/internal/semantic"
	"github.com/dakotahp/crystal-cove/internal/vault"
)

const (
	orphansSemanticHint     = " For pairs of notes that should link to each other, use similar_pairs."
	similarPairsDescription = "Scan a whole vault for pairs of notes that are close in meaning. kind links lists notes " +
		"that no link connects in either direction, closest first, as ideas for new links. kind copies lists notes " +
		"that say nearly the same thing, as candidates to merge; linked marks copies that already link to each " +
		"other. Each pair shows the section of each note that matched, as a heading path for get_section and an " +
		"excerpt. links always lists the nearest pairs, even when nothing is truly close, so judge each by its excerpts, and read both notes " +
		"before you merge or delete one. With folders, at least one note of the pair is inside them; with " +
		"exclude_folders, neither is. Notes of one kind, such as daily notes or an imported reference set, are close " +
		"to each other and can fill the list of links, so leave their folders out with exclude_folders. An edited " +
		"version of a note can be listed under links instead of copies. Each kind stops at 200 pairs. The first call after a change scans the vault " +
		"and can take several seconds or more. Results come in pages: pass next_offset as offset. For notes close " +
		"to one note, use related_notes."
)

type similarPairsInput struct {
	Vault          string   `json:"vault,omitempty" jsonschema:"name of the vault; optional when the server holds one vault"`
	Kind           string   `json:"kind" jsonschema:"links for notes that could link to each other but do not; copies for notes that say nearly the same thing"`
	Folders        []string `json:"folders,omitempty" jsonschema:"only pairs with at least one note inside these folders, subfolders included; the other note can be anywhere"`
	ExcludeFolders []string `json:"exclude_folders,omitempty" jsonschema:"leave out pairs with either note inside these folders, subfolders included"`
	Offset         int      `json:"offset,omitempty" jsonschema:"pair to start from; use next_offset from the previous page"`
	Limit          int      `json:"limit,omitempty" jsonschema:"maximum pairs to return (default 10)"`
}

// SimilarPair is two notes close in meaning, with the section of each that
// matched.
type SimilarPair struct {
	A            string   `json:"a" jsonschema:"path of one note"`
	B            string   `json:"b" jsonschema:"path of the other note"`
	AHeadingPath []string `json:"a_heading_path,omitempty" jsonschema:"the section of a that matched, for get_section; empty for text before the first heading"`
	BHeadingPath []string `json:"b_heading_path,omitempty" jsonschema:"the section of b that matched, for get_section; empty for text before the first heading"`
	AExcerpt     string   `json:"a_excerpt" jsonschema:"the start of that section of a"`
	BExcerpt     string   `json:"b_excerpt" jsonschema:"the start of that section of b"`
	Linked       bool     `json:"linked" jsonschema:"true when either note already links to the other; always false for kind links"`
}

// SimilarPairsResult is the outcome of similar_pairs.
type SimilarPairsResult struct {
	Pairs      []SimilarPair   `json:"pairs" jsonschema:"pairs of notes, closest first"`
	Total      int             `json:"total" jsonschema:"pairs across every page, at most 200"`
	NextOffset int             `json:"next_offset" jsonschema:"offset of the next page; -1 when this is the last page"`
	Index      semantic.Status `json:"index"`
}

func (s *Server) similarPairs(ctx context.Context, _ *mcp.CallToolRequest, in similarPairsInput) (*mcp.CallToolResult, *SimilarPairsResult, error) {
	v, ix, err := s.semanticIndex(in.Vault)
	if err != nil {
		return nil, nil, err
	}
	linked, err := linkedPairs(v)
	if err != nil {
		return nil, nil, err
	}
	filter := folderFilter{Folders: in.Folders, ExcludeFolders: in.ExcludeFolders}
	pairs, status, err := ix.SimilarPairs(ctx, semantic.PairQuery{
		Kind:    semantic.PairKind(in.Kind),
		Scope:   scopeKey(filter),
		Include: filter.includesPair,
		Linked:  linked,
	})
	if err != nil {
		return nil, nil, err
	}
	if len(pairs) == 0 && !status.Complete {
		return nil, nil, stillBuilding(v, status)
	}
	paths, err := v.Notes()
	if err != nil {
		return nil, nil, err
	}
	present := make(map[string]bool, len(paths))
	for _, p := range paths {
		present[p] = true
	}
	found := []SimilarPair{}
	for _, p := range pairs {
		// The index can hold a note for minutes after it was deleted.
		if !present[p.A.Path] || !present[p.B.Path] {
			continue
		}
		found = append(found, SimilarPair{
			A: p.A.Path, AHeadingPath: p.A.HeadingPath, AExcerpt: excerpt(p.A.Text),
			B: p.B.Path, BHeadingPath: p.B.HeadingPath, BExcerpt: excerpt(p.B.Text),
			Linked: p.Linked,
		})
	}
	page, next, err := pageOf(found, in.Offset, in.Limit, DefaultSemanticLimit)
	if err != nil {
		return nil, nil, err
	}
	return nil, &SimilarPairsResult{Pairs: page, Total: len(found), NextOffset: next, Index: status}, nil
}

// includesPair reports whether a pair has a note inside the folders asked for
// and none inside the excluded ones.
func (f folderFilter) includesPair(a, b string) bool {
	if len(f.Folders) > 0 && !inAnyFolder(a, f.Folders) && !inAnyFolder(b, f.Folders) {
		return false
	}
	return !inAnyFolder(a, f.ExcludeFolders) && !inAnyFolder(b, f.ExcludeFolders)
}

func linkedPairs(v *vault.Vault) (map[semantic.NotePair]bool, error) {
	resolver, err := resolverFor(v)
	if err != nil {
		return nil, err
	}
	linked := map[semantic.NotePair]bool{}
	_, err = eachNote(v, func(path string, n *notes.Note) error {
		for _, link := range n.Links() {
			if target, ok := resolver.Resolve(link.Target, path); ok && target != path {
				linked[semantic.NewNotePair(path, target)] = true
			}
		}
		return nil
	})
	return linked, err
}
