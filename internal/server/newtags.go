package server

import (
	"cmp"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dakotahp/crystal-cove/internal/notes"
	"github.com/dakotahp/crystal-cove/internal/vault"
)

const maxSimilarTags = 5

// NewTag is a tag a write added that no other note in the vault uses.
type NewTag struct {
	Tag     string     `json:"tag"`
	Similar []TagCount `json:"similar" jsonschema:"existing tags with close names and how many notes use each, closest first; empty when none is close"`
}

// tagReport is the part of a write tool's result that reports new tags.
type tagReport struct {
	NewTags []NewTag `json:"new_tags,omitempty" jsonschema:"tags this write added that no other note in the vault uses yet; before keeping one, check similar, since reusing an existing tag keeps the vault's tags consistent. Absent when the write added no new tag"`
}

type tagUse struct {
	tag   string
	count int
}

// noteTags returns a note's tags, or nil when it cannot be read or parsed.
func noteTags(v *vault.Vault, p string) []string {
	data, err := v.ReadAll(p)
	if err != nil {
		return nil
	}
	n, err := notes.Parse(data)
	if err != nil {
		return nil
	}
	return n.Tags
}

// newTagsAfter reads the note as the write left it and reports the tags it
// gained over before that no other note uses.
func newTagsAfter(v *vault.Vault, p string, before []string) []NewTag {
	return newTags(v, p, before, noteTags(v, p))
}

// newTags reports the tags in after but not in before that no note other
// than p uses, each with existing tags of close names. It scans the vault
// only when the write added a tag. The write has already succeeded, so a
// failed scan reports nothing rather than an error the caller would retry.
func newTags(v *vault.Vault, p string, before, after []string) []NewTag {
	had := map[string]bool{}
	for _, tag := range before {
		had[foldCase(tag)] = true
	}
	var added []string
	for _, tag := range after {
		if !had[foldCase(tag)] {
			added = append(added, tag)
		}
	}
	if len(added) == 0 {
		return nil
	}
	self := path.Clean(filepath.ToSlash(p))
	used := map[string]tagUse{}
	_, err := eachNote(v, func(other string, n *notes.Note) error {
		if path.Clean(other) == self {
			return nil
		}
		seen := map[string]bool{}
		for _, tag := range n.Tags {
			key := foldCase(tag)
			if seen[key] {
				continue
			}
			seen[key] = true
			u := used[key]
			if u.tag == "" {
				u.tag = tag
			}
			u.count++
			used[key] = u
		}
		return nil
	})
	if err != nil {
		return nil
	}
	var out []NewTag
	for _, tag := range added {
		if _, ok := used[foldCase(tag)]; !ok {
			out = append(out, NewTag{Tag: tag, Similar: similarTags(tag, used)})
		}
	}
	return out
}

// foldCase is how Obsidian compares tags: without regard to case.
func foldCase(tag string) string { return strings.ToLower(tag) }

// foldTag also drops the separators people swap between spellings of one
// tag, so to-read, to_read and ToRead compare equal.
func foldTag(tag string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '/' {
			return -1
		}
		return unicode.ToLower(r)
	}, tag)
}

// tagParts splits a tag into its words: at separators and where a lower
// case letter meets an upper case one.
func tagParts(tag string) []string {
	var parts []string
	var word []rune
	prev := rune(0)
	flush := func() {
		if len(word) > 0 {
			parts = append(parts, strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	for _, r := range tag {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			word = append(word, r)
		default:
			word = append(word, r)
		}
		prev = r
	}
	flush()
	return parts
}

const (
	sameSpelling = iota
	typo
	containsName
	sharesWord
	notClose
)

// minContained is the shortest name that counts as held inside another, so
// "ai" does not match every tag holding those two letters.
const minContained = 4

// closeness says how alike two tags' names are.
func closeness(a, b string) int {
	fa, fb := foldTag(a), foldTag(b)
	if fa == fb {
		return sameSpelling
	}
	shorter := min(utf8.RuneCountInString(fa), utf8.RuneCountInString(fb))
	if shorter >= minContained && editDistance(fa, fb) <= typoLimit(shorter) {
		return typo
	}
	if shorter >= minContained && (strings.Contains(fa, fb) || strings.Contains(fb, fa)) {
		return containsName
	}
	for _, pa := range tagParts(a) {
		for _, pb := range tagParts(b) {
			if partsMatch(pa, pb) {
				return sharesWord
			}
		}
	}
	return notClose
}

func partsMatch(a, b string) bool {
	if a == b {
		return utf8.RuneCountInString(a) >= 2
	}
	shorter := min(utf8.RuneCountInString(a), utf8.RuneCountInString(b))
	return shorter >= minContained && (strings.Contains(a, b) || strings.Contains(b, a))
}

func typoLimit(runes int) int {
	if runes < 8 {
		return 1
	}
	return 2
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// similarTags lists the used tags whose names are close to tag: closest
// first, then most used, at most maxSimilarTags.
func similarTags(tag string, used map[string]tagUse) []TagCount {
	type candidate struct {
		TagCount
		rank int
	}
	var found []candidate
	for _, u := range used {
		if rank := closeness(tag, u.tag); rank != notClose {
			found = append(found, candidate{TagCount{Tag: u.tag, Count: u.count}, rank})
		}
	}
	slices.SortFunc(found, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(b.Count, a.Count), cmp.Compare(a.Tag, b.Tag))
	})
	out := make([]TagCount, 0, min(len(found), maxSimilarTags))
	for _, c := range found[:min(len(found), maxSimilarTags)] {
		out = append(out, c.TagCount)
	}
	return out
}
