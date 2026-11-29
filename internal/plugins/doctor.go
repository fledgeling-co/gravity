package plugins

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Plugin and marketplace health diagnostics (EXT-11).

// DoctorStatus is the severity of one diagnostic check.
type DoctorStatus string

const (
	DoctorOK   DoctorStatus = "ok"
	DoctorWarn DoctorStatus = "warn"
	DoctorFail DoctorStatus = "fail"
)

// DoctorCheck is one diagnostic check result.
type DoctorCheck struct {
	Name    string
	Status  DoctorStatus
	Summary string
	Fix     string
	Fixed   bool
}

// Doctor inspects all registered marketplaces and installed plugins for missing
// roots, invalid manifests, broken symlinks, path escapes, and unreachable git
// remotes. When fix is true, recoverable issues (missing git marketplace clones,
// unmaterialized or orphaned plugin entries, broken symlinks inside plugin
// roots, and missing git commit SHAs) are repaired safely in place.
func (s *Store) Doctor(ctx context.Context, fix bool) ([]DoctorCheck, error) {
	var checks []DoctorCheck
	storeDirty := false

	// 1. Check marketplaces.
	for i := range s.Marketplaces {
		mk := &s.Marketplaces[i]
		label := "marketplace:" + mk.Name

		if _, err := os.Stat(mk.Path); err != nil {
			chk := DoctorCheck{
				Name:    label,
				Status:  DoctorFail,
				Summary: "marketplace directory is missing: " + mk.Path,
				Fix:     fmt.Sprintf("run gty plugin doctor --fix or gty marketplace remove %s", mk.Name),
			}
			if fix && mk.IsGit && mk.Source != "" && s.cacheDir != "" {
				cacheAbs, err1 := filepath.Abs(s.cacheDir)
				pathAbs, err2 := filepath.Abs(mk.Path)
				if err1 == nil && err2 == nil && pathAbs != cacheAbs && withinDir(cacheAbs, pathAbs) {
					cacheReal := cacheAbs
					if cr, crErr := filepath.EvalSymlinks(cacheAbs); crErr == nil {
						cacheReal = cr
					}
					// Verify no intermediate or leaf symlink redirects clone/RemoveAll outside cacheReal.
					_, lerr := os.Lstat(pathAbs)
					parentReal, perr := filepath.EvalSymlinks(filepath.Dir(pathAbs))
					if os.IsNotExist(lerr) && perr == nil && withinDir(cacheReal, parentReal) {
						safePath := filepath.Join(parentReal, filepath.Base(pathAbs))
						if safePath != cacheReal && withinDir(cacheReal, safePath) {
							if cerr := gitCloneSparse(ctx, mk.Source, safePath); cerr == nil {
								mk.Sparse = true
								storeDirty = true
								chk.Status = DoctorOK
								chk.Fixed = true
								chk.Summary = "re-cloned missing marketplace"
								chk.Fix = ""
							}
						}
					}
				}
			}
			checks = append(checks, chk)
			if chk.Status == DoctorFail {
				continue
			}
		}

		// Check marketplace manifest.
		if _, err := ReadMarketplaceManifest(mk.Path); err != nil {
			checks = append(checks, DoctorCheck{
				Name:    label + ":manifest",
				Status:  DoctorFail,
				Summary: "invalid marketplace manifest: " + err.Error(),
				Fix:     fmt.Sprintf("repair .gravity-plugin/marketplace.json or re-add %s", mk.Name),
			})
		} else {
			checks = append(checks, DoctorCheck{
				Name:    label,
				Status:  DoctorOK,
				Summary: "marketplace manifest valid",
			})
		}

		// Check broken symlinks inside .gravity-plugin/.
		for _, broken := range findBrokenSymlinks(filepath.Join(mk.Path, pluginDir)) {
			rel, _ := filepath.Rel(mk.Path, broken)
			chk := DoctorCheck{
				Name:    label + ":symlink",
				Status:  DoctorFail,
				Summary: "broken symlink in marketplace: " + rel,
				Fix:     "remove or repair the broken symlink",
			}
			checks = append(checks, chk)
		}

		// Check git remote reachability.
		if mk.IsGit {
			if err := gitCheckRemote(ctx, mk.Path); err != nil {
				checks = append(checks, DoctorCheck{
					Name:    label + ":remote",
					Status:  DoctorWarn,
					Summary: "git remote unreachable: " + firstLine(err.Error()),
					Fix:     "check network access or update marketplace remote URL",
				})
			} else {
				checks = append(checks, DoctorCheck{
					Name:    label + ":remote",
					Status:  DoctorOK,
					Summary: "git remote reachable",
				})
			}
		}
	}

	// 2. Check installed plugins.
	var keepPlugins []Installed
	for _, p := range s.Plugins {
		label := "plugin:" + p.Plugin + "@" + p.Marketplace
		mk, hasMk := s.marketplace(p.Marketplace)

		// Missing plugin root?
		if _, err := os.Stat(p.Root); err != nil {
			chk := DoctorCheck{
				Name:    label,
				Status:  DoctorFail,
				Summary: "installed plugin directory is missing: " + p.Root,
				Fix:     "run gty plugin doctor --fix to re-materialize or prune stale entry",
			}
			restored := false
			if fix {
				// First attempt to re-materialize from a sparse git marketplace.
				if hasMk && mk.IsGit {
					if man, merr := ReadMarketplaceManifest(mk.Path); merr == nil {
						for _, e := range man.Plugins {
							if e.Name == p.Plugin {
								if _, cerr := containPath(mk.Path, e.Source); cerr == nil {
									if aerr := gitSparseAdd(ctx, mk.Path, e.Source); aerr == nil {
										if root, cerr2 := containPath(mk.Path, e.Source); cerr2 == nil {
											if _, perr := ReadPluginManifest(root); perr == nil {
												p.Root = root
												if sha := gitHeadSHA(ctx, mk.Path); sha != "" {
													p.CommitSHA = sha
												}
												restored = true
												storeDirty = true
												chk.Status = DoctorOK
												chk.Fixed = true
												chk.Summary = "restored missing plugin from sparse marketplace"
												chk.Fix = ""
											}
										}
									}
								}
								break
							}
						}
					}
				}
				if !restored {
					// Root cannot be restored: safely prune the stale store record.
					storeDirty = true
					chk.Status = DoctorOK
					chk.Fixed = true
					chk.Summary = "removed stale plugin entry whose directory was missing"
					chk.Fix = ""
					checks = append(checks, chk)
					continue
				}
			}
			checks = append(checks, chk)
			keepPlugins = append(keepPlugins, p)
			if !restored {
				continue
			}
		} else {
			keepPlugins = append(keepPlugins, p)
		}

		// Verify containment inside marketplace root if marketplace is registered.
		if hasMk {
			mkReal := mk.Path
			if r, err := filepath.EvalSymlinks(mk.Path); err == nil {
				mkReal = r
			}
			rootReal := p.Root
			if r, err := filepath.EvalSymlinks(p.Root); err == nil {
				rootReal = r
			}
			if !withinDir(mkReal, rootReal) {
				checks = append(checks, DoctorCheck{
					Name:    label + ":containment",
					Status:  DoctorFail,
					Summary: "plugin root escapes its registered marketplace directory",
					Fix:     fmt.Sprintf("uninstall with gty plugin uninstall %s", p.Plugin),
				})
				continue
			}
		}

		// Check broken symlinks inside plugin root.
		brokenLinks := findBrokenSymlinks(p.Root)
		for _, broken := range brokenLinks {
			rel, _ := filepath.Rel(p.Root, broken)
			chk := DoctorCheck{
				Name:    label + ":symlink",
				Status:  DoctorFail,
				Summary: "broken symlink: " + rel,
				Fix:     "run gty plugin doctor --fix to remove broken symlink",
			}
			if fix && withinDir(p.Root, broken) {
				if fi, lerr := os.Lstat(broken); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
					if rerr := os.Remove(broken); rerr == nil {
						chk.Status = DoctorOK
						chk.Fixed = true
						chk.Summary = "removed broken symlink: " + rel
						chk.Fix = ""
					}
				}
			}
			checks = append(checks, chk)
		}

		// Validate plugin manifest and components.
		if issues := ValidatePlugin(p.Root); len(issues) > 0 {
			checks = append(checks, DoctorCheck{
				Name:    label + ":manifest",
				Status:  DoctorFail,
				Summary: strings.Join(issues, "; "),
				Fix:     fmt.Sprintf("repair manifest or reinstall %s@%s", p.Plugin, p.Marketplace),
			})
		} else {
			state := "enabled"
			if !p.Enabled {
				state = "disabled"
			}
			checks = append(checks, DoctorCheck{
				Name:    label,
				Status:  DoctorOK,
				Summary: fmt.Sprintf("manifest valid (%s)", state),
			})
		}

		// Backfill missing commit SHA on git-backed plugins.
		if hasMk && mk.IsGit && p.CommitSHA == "" {
			chk := DoctorCheck{
				Name:    label + ":commit",
				Status:  DoctorWarn,
				Summary: "installed commit SHA not recorded",
				Fix:     "run gty plugin doctor --fix to record current commit SHA",
			}
			if fix {
				if sha := gitHeadSHA(ctx, mk.Path); sha != "" {
					keepPlugins[len(keepPlugins)-1].CommitSHA = sha
					storeDirty = true
					chk.Status = DoctorOK
					chk.Fixed = true
					chk.Summary = "recorded commit SHA " + shortSHA(sha)
					chk.Fix = ""
				}
			}
			checks = append(checks, chk)
		}
	}

	if storeDirty {
		s.Plugins = keepPlugins
		if err := s.save(); err != nil {
			return checks, err
		}
	}

	if len(checks) == 0 {
		checks = append(checks, DoctorCheck{
			Name:    "plugins",
			Status:  DoctorOK,
			Summary: "no marketplaces or plugins configured",
		})
	}
	return checks, nil
}

// findBrokenSymlinks walks root and returns paths of symbolic links whose
// targets cannot be stat'd.
func findBrokenSymlinks(root string) []string {
	var broken []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Name() == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			if _, serr := os.Stat(path); serr != nil {
				broken = append(broken, path)
			}
		}
		return nil
	})
	return broken
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
