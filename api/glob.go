package api

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/kuleuven/iron/msg"
)

// Glob finds records matching the given glob pattern, and calls the given function for each match.
// The pattern is matched component-by-component using filepath.Match against directory entries
// obtained via ListSubCollections and ListDataObjectsInCollection.
//
// If the pattern is absolute, absolute paths are passed to walkFn.
// If the pattern is relative, the search is within root and relative paths are passed to walkFn.
// If the function returns an error or SkipAll, the traversal is stopped.
// If the pattern is malformed, filepath.ErrBadPattern is returned.
func (api *API) Glob(ctx context.Context, root, pattern string, walkFn WalkFunc) error {
	abs := strings.HasPrefix(pattern, "/")

	var absPattern string

	if abs {
		absPattern = pattern
	} else {
		absPattern = strings.TrimSuffix(root, "/") + "/" + pattern
	}

	dir, parts := splitGlobPrefix(absPattern)

	if len(parts) == 0 {
		// No wildcards - exact path lookup
		p := globPath(root, dir, abs)

		rec, err := api.GetRecord(ctx, dir)
		if err != nil {
			err = walkFn(p, nil, err)
		} else {
			err = walkFn(p, rec, nil)
		}

		if err == SkipAll {
			return nil
		}

		return err
	}

	// Validate the pattern up front, so matching errors cannot be ignored later
	for _, part := range parts {
		if _, err := filepath.Match(part, ""); err != nil {
			return err
		}
	}

	err := api.globMatch(ctx, root, dir, parts, abs, walkFn)
	if err == SkipAll {
		return nil
	}

	return err
}

func (api *API) globMatch(ctx context.Context, root, dir string, parts []string, abs bool, walkFn WalkFunc) error {
	pattern := parts[0]
	remaining := parts[1:]

	// Static path component — descend without querying
	if !hasMeta(pattern) && len(remaining) > 0 {
		return api.globMatch(ctx, root, joinGlobDir(dir, pattern), remaining, abs, walkFn)
	}

	if len(remaining) == 0 {
		return api.globMatchLast(ctx, root, dir, pattern, abs, walkFn)
	}

	likePattern := globToLike(pattern)

	subcols, err := api.ListCollections(ctx,
		Equal(msg.ICAT_COLUMN_COLL_PARENT_NAME, dir),
		Like(msg.ICAT_COLUMN_COLL_NAME, EscapeLike(joinGlobDir(dir, ""))+likePattern),
	)
	if err != nil {
		return err
	}

	for i := range subcols {
		// The root collection is its own parent
		if subcols[i].Path == "/" {
			continue
		}

		if matched, _ := filepath.Match(pattern, subcols[i].Name()); !matched { //nolint:errcheck
			continue
		}

		err = api.globMatch(ctx, root, subcols[i].Path, remaining, abs, walkFn)
		if err != nil {
			return err
		}
	}

	return nil
}

func (api *API) globMatchLast(ctx context.Context, root, dir, pattern string, abs bool, walkFn WalkFunc) error {
	likePattern := globToLike(pattern)

	subcols, err := api.ListCollections(ctx,
		Equal(msg.ICAT_COLUMN_COLL_PARENT_NAME, dir),
		Like(msg.ICAT_COLUMN_COLL_NAME, EscapeLike(joinGlobDir(dir, ""))+likePattern),
	)
	if err != nil {
		return err
	}

	for i := range subcols {
		// The root collection is its own parent
		if subcols[i].Path == "/" {
			continue
		}

		if matched, _ := filepath.Match(pattern, subcols[i].Name()); !matched { //nolint:errcheck
			continue
		}

		err = walkFn(globPath(root, subcols[i].Path, abs), &record{FileInfo: &subcols[i]}, nil)
		if err != nil {
			return err
		}
	}

	objects, err := api.ListDataObjects(ctx,
		Equal(msg.ICAT_COLUMN_COLL_NAME, dir),
		Like(msg.ICAT_COLUMN_DATA_NAME, likePattern),
	)
	if err != nil {
		return err
	}

	for i := range objects {
		if matched, _ := filepath.Match(pattern, objects[i].Name()); !matched { //nolint:errcheck
			continue
		}

		if err := walkFn(globPath(root, objects[i].Path, abs), &record{FileInfo: &objects[i]}, nil); err != nil {
			return err
		}
	}

	return nil
}

// joinGlobDir appends a path component to dir, avoiding a double slash for the root collection.
func joinGlobDir(dir, name string) string {
	return strings.TrimSuffix(dir, "/") + "/" + name
}

// hasMeta reports whether the given string contains any glob meta characters.
func hasMeta(s string) bool {
	return strings.ContainsAny(s, `*?[\`)
}

// globToLike converts a glob pattern to a SQL LIKE pattern.
// Glob metacharacters are translated as follows:
//   - * → %
//   - ? → _
//   - [...] → % (character classes cannot be expressed in LIKE; filepath.Match refines the result)
//   - Literal %, _, and backslashes in the glob are escaped with a backslash.
func globToLike(pattern string) string {
	var b strings.Builder

	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*':
			b.WriteByte('%')
		case '?':
			b.WriteByte('_')
		case '[':
			// Skip entire character class; replace with % wildcard
			b.WriteByte('%')

			i = skipClass(pattern, i)
		case '\\':
			// Escaped character in glob — emit literally, but escape if it is a LIKE metachar
			if i+1 < len(pattern) {
				i++

				writeLikeLiteral(&b, pattern[i])
			}
		case '%', '_':
			writeLikeLiteral(&b, pattern[i])
		default:
			b.WriteByte(pattern[i])
		}
	}

	return b.String()
}

// skipClass returns the index of the closing bracket of the character class starting
// at pattern[start] == '[', following the syntax of filepath.Match: an optional '^',
// backslash escapes, and a ']' that closes the class only after at least one item.
// If the class is not closed, the length of the pattern is returned.
func skipClass(pattern string, start int) int {
	i := start + 1

	if i < len(pattern) && pattern[i] == '^' {
		i++
	}

	for items := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case ']':
			if items > 0 {
				return i
			}

			items++
		case '\\':
			i++

			items++
		default:
			items++
		}
	}

	return len(pattern)
}

// splitGlobPrefix splits an absolute glob pattern into a static directory prefix
// (containing no glob meta characters) and the remaining pattern parts.
func splitGlobPrefix(absPattern string) (string, []string) {
	components := strings.Split(absPattern, "/")

	i := 0
	for i < len(components) {
		if hasMeta(components[i]) {
			break
		}

		i++
	}

	dir := strings.Join(components[:i], "/")
	if dir == "" {
		dir = "/"
	}

	return dir, components[i:]
}

// globPath returns the path to pass to walkFn: absolute if the pattern was
// absolute, or relative to root otherwise.
func globPath(root, absPath string, abs bool) string {
	if abs {
		return absPath
	}

	rel := strings.TrimPrefix(absPath, root)
	rel = strings.TrimPrefix(rel, "/")

	if rel == "" {
		return "."
	}

	return rel
}
