package main

// Junk cleaning: temporary files, caches, crash reports and the recycle bin.
// Only the contents of the listed folders are removed; files that are in use are skipped.

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Junk is one kind of junk (for example "Temporary files") and the folders it lives in.
type Junk struct {
	ID    string   `json:"id"`
	Paths []string `json:"-"`
	Size  int64    `json:"size"`
	Files int      `json:"files"`
	Safe  bool     `json:"safe"` // ticked by default
	// MinAge: only files older than this are removed (fresh temp files may still be needed)
	MinAge time.Duration `json:"-"`
	// Special: "trash" is the recycle bin, handled by the system
	Special string `json:"special,omitempty"`
}

type cleanResult struct {
	Freed   int64 `json:"freed"`
	Removed int   `json:"removed"`
	Skipped int   `json:"skipped"`
}

func existing(paths ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		matches, _ := filepath.Glob(p)
		for _, m := range matches {
			k := strings.ToLower(m)
			if st, err := os.Stat(m); err == nil && st.IsDir() && !seen[k] {
				seen[k] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// walkFiles calls f for every file under the folders (not following links).
func walkFiles(paths []string, f func(path string, d fs.DirEntry)) {
	for _, root := range paths {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if !d.IsDir() {
				f(p, d)
			}
			return nil
		})
	}
}

func scanJunk() []Junk {
	list := junkTargets()
	var wg sync.WaitGroup
	for i := range list {
		j := &list[i]
		if j.Special == "trash" {
			j.Size, j.Files = trashInfo()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cut := time.Now().Add(-j.MinAge)
			walkFiles(j.Paths, func(p string, d fs.DirEntry) {
				if info, err := d.Info(); err == nil && (j.MinAge == 0 || info.ModTime().Before(cut)) {
					j.Size += info.Size()
					j.Files++
				}
			})
		}()
	}
	wg.Wait()
	sort.SliceStable(list, func(a, b int) bool { return list[a].Size > list[b].Size })
	return list
}

func cleanJunk(ids []string) cleanResult {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var res cleanResult
	for _, j := range junkTargets() {
		if !want[j.ID] {
			continue
		}
		if j.Special == "trash" {
			size, n := trashInfo()
			if emptyTrash() == nil {
				res.Freed += size
				res.Removed += n
			}
			continue
		}
		cut := time.Now().Add(-j.MinAge)
		walkFiles(j.Paths, func(p string, d fs.DirEntry) {
			info, err := d.Info()
			if err != nil || (j.MinAge > 0 && !info.ModTime().Before(cut)) {
				return
			}
			if os.Remove(p) == nil {
				res.Freed += info.Size()
				res.Removed++
			} else {
				res.Skipped++
			}
		})
		// remove folders that are now empty (deepest first), but never the junk folder itself
		for _, root := range j.Paths {
			var dirs []string
			filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.IsDir() && p != root {
					dirs = append(dirs, p)
				}
				return nil
			})
			for i := len(dirs) - 1; i >= 0; i-- {
				os.Remove(dirs[i]) // fails when not empty: fine
			}
		}
	}
	return res
}

// ---------- big files ----------

type BigFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Mod  int64  `json:"mod"`
}

// bigFiles finds the largest files in the user's folders.
func bigFiles(roots []string, min int64, limit int) []BigFile {
	var out []BigFile
	skip := map[string]bool{"appdata": true, "library": true, ".cache": true, "node_modules": true, ".git": true, "$recycle.bin": true, ".trash": true, ".local": true}
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if p != root && (skip[strings.ToLower(d.Name())] || strings.HasPrefix(d.Name(), ".")) {
					return fs.SkipDir
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if info, err := d.Info(); err == nil && info.Size() >= min {
				out = append(out, BigFile{p, info.Size(), info.ModTime().Unix()})
			}
			return nil
		})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Size > out[b].Size })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func userRoots() []string {
	home, _ := os.UserHomeDir()
	var out []string
	for _, n := range []string{"Desktop", "Documents", "Downloads", "Videos", "Movies", "Pictures", "Music", "OneDrive"} {
		if st, err := os.Stat(filepath.Join(home, n)); err == nil && st.IsDir() {
			out = append(out, filepath.Join(home, n))
		}
	}
	if len(out) == 0 {
		out = append(out, home)
	}
	return out
}

// moveToTrash removes a big file the user chose. On Windows it goes to the recycle bin.
func deleteFile(p string) error {
	for _, r := range userRoots() {
		if strings.HasPrefix(strings.ToLower(p), strings.ToLower(r)+string(os.PathSeparator)) {
			return trashFile(p)
		}
	}
	return os.ErrPermission
}
