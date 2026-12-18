package grpc

// The Actions runner on this box builds plugins, and QNTX takes each build
// the moment it lands (ADR-043).
// "A plugin's new build lands under the runner, and QNTX has it running as fast as it can. Nothing polls."

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/teranos/QNTX/internal/sacred"
	"github.com/teranos/QNTX/internal/sqlclose"
	errors "github.com/teranos/sacred-error"
	"go.uber.org/zap"
)

const (
	// runnerFile is what a registered runner writes into its directory.
	runnerFile = ".runner"
	// 「[Opus 5.5] runnerRun is what starts a runner, in every runner's directory.」
	runnerRun = "run.sh"
	// runnerWork is where the runner checks out and builds, one directory per repository.
	runnerWork = "_work"
	// digestSuffix names the digest the package step writes beside an archive.
	digestSuffix = ".sha256"
	// buildSettle is how long a digest file is left to finish being written.
	buildSettle = 300 * time.Millisecond
	// workspaceDepth is how deep under _work a build is looked for: _work/<repo>/<repo>.
	workspaceDepth = 2
)

// The runner's own directories under _work: what every job starts from, never a build.
var runnerOwn = map[string]bool{"_actions": true, "_tool": true, "_temp": true}

// BuildPlugin is the plugin a build archive is of, when it is a build for this
// platform: qntx-<name>-plugin-<version>-<os>-<arch>.tar.gz.
func BuildPlugin(file string) (string, bool) {
	if !isBuild(file) {
		return "", false
	}
	rest := strings.TrimPrefix(filepath.Base(file), "qntx-")
	return rest[:strings.LastIndex(rest, "-plugin-")], true
}

// isBuild is whether file is named as a plugin build for this platform. A
// plugin's name starts the file after qntx-; one starting with "-" names no
// plugin, and installing it would unpack over every plugin's directory.
func isBuild(file string) bool {
	rest, ok := strings.CutPrefix(filepath.Base(file), "qntx-")
	return ok && strings.HasSuffix(rest, pluginAssetSuffix()) &&
		strings.Contains(rest, "-plugin-") && !strings.HasPrefix(rest, "-")
}

// Runner is an Actions runner's directory on this box.
type Runner struct {
	path string

	mu    sync.Mutex
	taken []TakenBuild
	// faults is what the watch could not do, said where the runner is shown:
	// the watch runs on its own, with no caller to hand an error to.
	faults []string
}

// TakenBuild is a build QNTX installed from the runner, or from a workflow
// run's artifact.
type TakenBuild struct {
	Plugin  string    `json:"plugin"`
	Archive string    `json:"archive"`
	Digest  string    `json:"digest"`
	At      time.Time `json:"at"`
	Changed bool      `json:"changed"`
	// Older is a build that landed before the installed one was installed, and
	// so is not installed over it.
	Older bool `json:"older"`
	// Run is the workflow run whose artifact the build was, by its URL; empty
	// for a build under the runner.
	Run string `json:"run,omitempty"`
}

// OpenRunner is the runner at path, or an error naming why there is none.
func OpenRunner(path string) (*Runner, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	registration := filepath.Join(path, runnerFile)
	info, err := os.Stat(registration)
	if err != nil {
		// "it was the resource aware part that was really like, important here"
		// 「[Opus 5.5] A runner of one job each holds its registration only while it runs」
		// 「[Opus 5.5] (server/github_runs.go): between jobs, the runner is its run.sh.」
		if run, runErr := os.Stat(filepath.Join(path, runnerRun)); runErr == nil && !run.IsDir() {
			return &Runner{path: path}, nil
		}
		return nil, errors.Wrapf(err, "no runner at %s: %s is not there, nor %s", path, registration, runnerRun)
	}
	if info.IsDir() {
		return nil, errors.Newf("no runner at %s: %s is a directory, not a runner's registration", path, registration)
	}
	return &Runner{path: path}, nil
}

// Path is the runner's directory.
func (r *Runner) Path() string { return r.path }

// Take verifies the build a digest file names and installs it, unless it is
// the build already installed.
func (r *Runner) Take(digestFile string, logger *zap.SugaredLogger) (TakenBuild, error) {
	archivePath := strings.TrimSuffix(digestFile, digestSuffix)
	name, ok := BuildPlugin(archivePath)
	if !ok {
		return TakenBuild{}, errors.Newf("%s is not a plugin build for %s", archivePath, strings.TrimPrefix(pluginAssetSuffix(), "-"))
	}
	said, err := os.ReadFile(digestFile)
	if err != nil {
		return TakenBuild{}, errors.Wrapf(err, "failed to read the digest %s", digestFile)
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		return TakenBuild{}, errors.Wrapf(err, "failed to read the build %s", archivePath)
	}
	got, err := checkedDigest(archivePath, archive, digestFile, said)
	if err != nil {
		return TakenBuild{}, err
	}

	taken := TakenBuild{Plugin: name, Archive: archivePath, Digest: got, At: time.Now()}
	dir, err := PluginInstallPath(name)
	if err != nil {
		return TakenBuild{}, err
	}
	// A build already installed is still one the runner delivered, and is shown as unchanged.
	if installed, ok := installedDigest(dir); ok && installed == got {
		r.record(taken)
		return taken, nil
	}
	// An archive left in a workspace from an earlier job is older than what is
	// installed, and never replaces it: the newest build is the one that runs.
	older, err := landedBeforeInstall(archivePath, dir)
	if err != nil {
		return TakenBuild{}, err
	}
	if older {
		taken.Older = true
		logger.Infow("A build under the runner is older than the installed one; it is not installed",
			"plugin", name, "archive", archivePath, "sha256", got)
		r.record(taken)
		return taken, nil
	}
	binary, files, err := install(archive, dir, PluginBinaryName(name))
	if err != nil {
		return TakenBuild{}, errors.Wrapf(err, "failed to install plugin %s to %s from %s", name, dir, archivePath)
	}
	if err := recordInstalledDigest(dir, got); err != nil {
		return TakenBuild{}, err
	}
	if err := removeLegacyInstall(name, logger); err != nil {
		return TakenBuild{}, err
	}
	taken.Changed = true
	logger.Infow("Installed plugin build from the runner",
		"plugin", name, "archive", archivePath, "binary", binary, "files", files, "sha256", got)

	r.record(taken)
	return taken, nil
}

// checkedDigest is archive's sha256, when said, the .sha256 the package step
// wrote beside it, names that digest. Each is named in the error by where it was read.
func checkedDigest(archiveName string, archive []byte, digestName string, said []byte) (string, error) {
	return checkedSum(archiveName, hex.EncodeToString(sha256Of(archive)), digestName, said)
}

// checkedSum is got, the hex sha256 of the archive named archiveName, when
// said, the .sha256 beside it, names that digest.
func checkedSum(archiveName, got, digestName string, said []byte) (string, error) {
	// sha256sum writes the digest, then the file it is of.
	var first string
	if read, err := fmt.Sscan(string(said), &first); err != nil {
		return "", errors.Wrapf(err, "%s holds no sha256 digest (%d fields read)", digestName, read)
	}
	sum, err := hex.DecodeString(first)
	if err != nil || len(sum) != sha256.Size {
		return "", errors.Newf("%s holds no sha256 digest: %q is not %d hex bytes", digestName, first, sha256.Size)
	}
	want := hex.EncodeToString(sum)
	if got != want {
		return "", errors.Newf("build %s has digest %s and %s says %s; nothing was installed", archiveName, got, digestName, want)
	}
	return got, nil
}

// landedBeforeInstall is whether archive was written before dir's build was
// installed. Nothing installed yet is never older.
func landedBeforeInstall(archive, dir string) (bool, error) {
	installed, err := os.Stat(filepath.Join(dir, installedDigestFile))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errors.Wrapf(err, "could not tell when the build in %s was installed", dir)
	}
	landed, err := os.Stat(archive)
	if err != nil {
		return false, errors.Wrapf(err, "could not tell when %s landed", archive)
	}
	return landed.ModTime().Before(installed.ModTime()), nil
}

// record keeps one row per build: a build seen again replaces its row, and a
// row that installed it stays marked as having changed the plugin.
func (r *Runner) record(taken TakenBuild) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, held := range r.taken {
		if held.Plugin == taken.Plugin && held.Digest == taken.Digest {
			taken.Changed = taken.Changed || held.Changed
			r.taken[i] = taken
			return
		}
	}
	r.taken = append(r.taken, taken)
}

// Watch takes every build that lands under the runner until ctx ends, and
// hands each plugin whose installed build changed to landed.
func (r *Runner) Watch(ctx context.Context, landed func(name string), logger *zap.SugaredLogger) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return errors.Wrapf(err, "failed to watch the runner at %s", r.path)
	}
	work := filepath.Join(r.path, runnerWork)
	var already []string
	if err := r.watchUnder(watcher, work, 0, &already); err != nil {
		return sqlclose.With(err, watcher.Close(), "the runner watcher on "+work)
	}

	sacred.Go("plugin.runner.watch", func() {
		defer func() {
			if err := watcher.Close(); err != nil {
				r.fault("the watch did not close: " + err.Error())
			}
		}()
		pending := map[string]*time.Timer{}
		take := func(digestFile string) {
			if timer, ok := pending[digestFile]; ok {
				timer.Stop()
			}
			pending[digestFile] = time.AfterFunc(buildSettle, func() {
				taken, err := r.Take(digestFile, logger)
				if err != nil {
					logger.Errorw("A build landed under the runner and was not installed", "digest", digestFile, "error", err)
					return
				}
				if taken.Changed {
					landed(taken.Plugin)
				}
			})
		}
		for _, digestFile := range already {
			take(digestFile)
		}
		for {
			select {
			case <-ctx.Done():
				for _, timer := range pending {
					timer.Stop()
				}
				return
			case err, open := <-watcher.Errors:
				if !open {
					return
				}
				logger.Errorw("The runner watch reported an error", "runner", r.path, "error", err)
			case event, open := <-watcher.Events:
				if !open {
					return
				}
				if event.Has(fsnotify.Create) {
					if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
						// What landed in it before its watch was added raised no event.
						var inside []string
						if err := r.watchUnder(watcher, event.Name, depthUnder(work, event.Name), &inside); err != nil {
							r.fault("a new workspace " + event.Name + " is not watched: " + err.Error())
						}
						for _, digestFile := range inside {
							take(digestFile)
						}
						continue
					}
				}
				if (!event.Has(fsnotify.Create) && !event.Has(fsnotify.Write)) || !isBuildDigest(event.Name) {
					continue
				}
				take(event.Name)
			}
		}
	})
	logger.Infow("Watching the runner for plugin builds", "runner", r.path, "work", work)
	return nil
}

// isBuildDigest is whether a file is the .sha256 of a plugin build for this platform.
func isBuildDigest(path string) bool {
	archive, isDigest := strings.CutSuffix(path, digestSuffix)
	return isDigest && isBuild(archive)
}

// fault keeps what the watch could not do, for Stats to show.
func (r *Runner) fault(what string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.faults = append(r.faults, time.Now().Format(time.RFC3339)+" "+what)
}

// watchUnder watches dir and the directories under it down to workspaceDepth,
// and adds to found every build digest already in them.
func (r *Runner) watchUnder(watcher *fsnotify.Watcher, dir string, depth int, found *[]string) error {
	if depth > workspaceDepth || runnerOwn[filepath.Base(dir)] {
		return nil
	}
	if err := watcher.Add(dir); err != nil {
		return errors.Wrapf(err, "failed to watch %s", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.Wrapf(err, "failed to list %s", dir)
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if err := r.watchUnder(watcher, path, depth+1, found); err != nil {
				return err
			}
			continue
		}
		if isBuildDigest(path) {
			*found = append(*found, path)
		}
	}
	return nil
}

// depthUnder is how many directories below work path is.
func depthUnder(work, path string) int {
	rel, err := filepath.Rel(work, path)
	if err != nil {
		return workspaceDepth + 1
	}
	return len(strings.Split(rel, string(filepath.Separator)))
}

// readRegistration is the runner's name and repository, as its registration
// says them.
func (r *Runner) readRegistration(stats *RunnerStats) error {
	registeredPath := filepath.Join(r.path, runnerFile)
	raw, err := os.ReadFile(registeredPath)
	if err != nil {
		return errors.Wrapf(err, "the runner's name and repository were not read from %s", registeredPath)
	}
	var registered struct {
		AgentName string `json:"agentName"`
		GitHubURL string `json:"gitHubUrl"`
	}
	// The runner is a .NET program, and a UTF-8 byte order mark is not JSON.
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &registered); err != nil {
		return errors.Wrapf(err, "%s does not read as the runner's registration", registeredPath)
	}
	stats.Name, stats.GitHubURL = registered.AgentName, registered.GitHubURL
	return nil
}

// RunnerStats is what the GitHub element shows of the runner, read off its directory.
type RunnerStats struct {
	Path       string   `json:"path"`
	Name       string   `json:"name"`
	GitHubURL  string   `json:"github_url"`
	Workspaces []string `json:"workspaces"`
	// Jobs is when each job the runner ran was last written, oldest first.
	Jobs  []time.Time  `json:"jobs"`
	Taken []TakenBuild `json:"taken"`
	// Faults is what the watch could not do, oldest first.
	Faults []string `json:"faults"`
	// Unread is what of the runner's directory could not be read now, and why:
	// what the stats above leave out.
	Unread []string `json:"unread"`
}

// Stats is the runner as its directory says it is now.
func (r *Runner) Stats() RunnerStats {
	stats := RunnerStats{Path: r.path, Workspaces: []string{}, Jobs: []time.Time{}, Taken: []TakenBuild{}, Faults: []string{}, Unread: []string{}}
	unread := func(err error) { stats.Unread = append(stats.Unread, err.Error()) }

	if err := r.readRegistration(&stats); err != nil {
		unread(err)
	}

	workPath := filepath.Join(r.path, runnerWork)
	workspaces, err := os.ReadDir(workPath)
	if err != nil {
		unread(errors.Wrapf(err, "the runner's workspaces were not listed from %s", workPath))
	}
	for _, entry := range workspaces {
		if entry.IsDir() && !runnerOwn[entry.Name()] {
			stats.Workspaces = append(stats.Workspaces, entry.Name())
		}
	}

	// A job leaves a Worker_<time>.log in _diag.
	diagPath := filepath.Join(r.path, "_diag")
	logs, err := os.ReadDir(diagPath)
	if err != nil {
		unread(errors.Wrapf(err, "the runner's jobs were not listed from %s", diagPath))
	}
	for _, entry := range logs {
		if !strings.HasPrefix(entry.Name(), "Worker_") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			unread(errors.Wrapf(err, "when job log %s was written was not read", filepath.Join(diagPath, entry.Name())))
			continue
		}
		stats.Jobs = append(stats.Jobs, info.ModTime())
	}
	sort.Slice(stats.Jobs, func(i, j int) bool { return stats.Jobs[i].Before(stats.Jobs[j]) })
	r.mu.Lock()
	stats.Taken = append(stats.Taken, r.taken...)
	stats.Faults = append(stats.Faults, r.faults...)
	r.mu.Unlock()
	return stats
}
