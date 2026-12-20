package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
)

// Folder scope (atlas/rfc/0020-native-task-tree.md, "Folder scope"): a task names the
// absolute folders it is about, and a read with folder lists the task bound to that
// folder and its subtree, so an agent in a folder that is no git repository still finds
// its project's open work.

// cleanFolder is folder cleaned (no trailing slash, no . or ..), or INVALID_ARGUMENT
// when it is not absolute. field names it in the refusal.
func cleanFolder(field, folder string) (string, error) {
	if !filepath.IsAbs(folder) {
		return "", invalid("%s %q is not an absolute path; give the full path, such as /Users/me/company/project", field, folder)
	}
	return filepath.Clean(folder), nil
}

// cleanFolders cleans each folder, drops repeats and keeps the order; nil is none.
func cleanFolders(folders []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, f := range folders {
		c, err := cleanFolder("folders", f)
		if err != nil {
			return nil, err
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// boundFolder finds the live task bound to folder: the one whose folders hold the longest
// path that is folder or a parent directory of it, by whole path segments (/a/b holds
// /a/b/c, not /a/bc; the separator is the platform's, so C:\\a holds C:\\a\\b). It answers "" when no task is bound. folder is clean.
func (st *Store) boundFolder(ctx context.Context, folder string) (string, error) {
	var id string
	sep := string(filepath.Separator)
	err := st.db.QueryRowContext(ctx, `SELECT id FROM (
			SELECT id, unnest(folders) AS f FROM tasks WHERE NOT deleted
		) WHERE f = ? OR starts_with(?, CASE WHEN ends_with(f, ?) THEN f ELSE f || ? END)
		ORDER BY length(f) DESC, id LIMIT 1`, folder, folder, sep, sep).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// folderScope is the task a read with folder is scoped to. With no folder it is "", nil.
// When folder is bound to no task, top is "" and hint says how to bind it.
func (st *Store) folderScope(ctx context.Context, folder string) (top, hint string, err error) {
	if folder == "" {
		return "", "", nil
	}
	clean, err := cleanFolder("folder", folder)
	if err != nil {
		return "", "", err
	}
	top, err = st.boundFolder(ctx, clean)
	if err != nil || top != "" {
		return top, "", err
	}
	return "", noFolderHint(clean), nil
}

// noFolderHint says that no project is bound to folder and how to bind one.
func noFolderHint(folder string) string {
	return fmt.Sprintf("No project is bound to %s or a folder above it, so nothing is listed (other projects may have open tasks). "+
		"Bind it: UpdateTask on the project's root with update_mask folders and task.folders [%q], "+
		"or AddTask a new project with folders [%q]. Then list again with folder.", folder, folder, folder)
}
