# Mortar

Mortar assembles an Urbit desk from local directories and GitHub repositories. It is a single Go CLI and does not invoke or depend on `git`.

## Install

Install the latest release on Linux or macOS (`amd64` or `arm64`):

```sh
curl -fsSL https://raw.githubusercontent.com/tinnus-napbus/mortar/master/install.sh | sh
```

This verifies the release's SHA-256 checksum and installs the executable as `~/.local/bin/mortar`. To select another directory:

```sh
curl -fsSL https://raw.githubusercontent.com/tinnus-napbus/mortar/master/install.sh \
  | MORTAR_INSTALL_DIR=/usr/local/bin sh
```

Make sure the selected directory is on `PATH`.

### Build from source

Build from source with Go 1.22 or newer:

```sh
make build VERSION=v0.1.0
./mortar-linux-amd64 --version
```

The Makefile produces a statically linked `mortar-<os>-<arch>` binary using Go's `GOOS` and `GOARCH` names directly. `VERSION` defaults to `dev`. You can cross-compile or override the filename, for example:

```sh
make build VERSION=v0.1.0 GOOS=linux GOARCH=arm64
make build VERSION=v0.1.0 OUTPUT=mortar
```

Running Mortar without a command prints its usage. The command examples below assume the binary is available as `mortar`.

## Releases

Pushing a tag whose name starts with `v` runs the GitHub Actions release workflow. It tests Mortar, cross-compiles Linux and macOS binaries for `amd64` and `arm64`, generates a SHA-256 file for each binary, and attaches all eight files to a GitHub Release. The tag name is embedded as the binary version.

```sh
git tag -a v0.1.0 -m "Mortar v0.1.0"
git push origin v0.1.0
```

The resulting binaries are:

```text
mortar-linux-amd64
mortar-linux-arm64
mortar-darwin-amd64
mortar-darwin-arm64
```

`mortar build` reads `mortar.yaml` in the current directory by default. Use another file with `mortar build --config path/to/mortar.yaml`. Paths in the configuration are relative to the configuration file. In contrast, relative `--output` and `--state` command-line overrides are relative to the shell's working directory.

Build the configured output:

```sh
mortar build

# Absolute overrides may be anywhere on the filesystem.
mortar build --output /srv/urbit/desks/app --state /var/cache/mortar/app
```

`--output` overrides the YAML `output` value for the top-level build. `--state` overrides the default `.mortar` state directory and stores GitHub archives, extracted sources, recursive workspaces, nested caches, and successful-build hash records beneath the selected location. Relative overrides are resolved from the current working directory. The output and state directories must not overlap or contain a local module's source, and the filesystem root itself is rejected as either override. These options do not modify the configured paths in `mortar.yaml`.

Update branch-pinned GitHub revisions:

```sh
mortar update
mortar update --config path/to/mortar.yaml
```

`update` resolves every GitHub module's branch through GitHub's API and replaces or inserts its `revision` field. To update only one module, pass its name: `mortar update dependency` or `mortar update dependency --config path/to/mortar.yaml`. All selected branches are resolved before the configuration is updated, so a failed lookup leaves the file unchanged. Blank lines, comments, indentation, field ordering, and file permissions are preserved.

Remove unmodified generated outputs:

```sh
mortar clean
mortar clean --config path/to/mortar.yaml
mortar clean --output /srv/urbit/desks/app --state /var/cache/mortar/app
```

`clean` checks the output against the file hashes saved by its last successful build. Every remaining tracked file must still have its saved SHA-256 hash, and no untracked files may be present. A tracked file that has already been deleted is harmless. Use the same `--output` and `--state` values used for the build when cleaning an overridden build. An already-absent output needs no cleanup. If the output contains a modified or extra file, Mortar leaves it untouched and lists the differences. An existing output without a successful-build record is never removed. State/cache data is retained.

## Configuration

```yaml
output: dist

local my-local-desk:
  path: ./source
  root: foo
  prefix: local
  include:
    - bar
    - baz/specific.hoon
  exclude:
    - bar/private
  priority: 100

github dependency:
  repo: owner/repository
  branch: main
  revision: 0123456789abcdef0123456789abcdef01234567
  root: desk
  prefix: upstream
  include:
    - lib
    - sur
  exclude:
    - lib/not-this.hoon
  priority: 10
```

Modules are top-level entries. Their keys have the form `local <name>` or `github <name>`; names must be unique.

- A local module's `path` selects a directory. The directory may be `.` but cannot escape the directory containing `mortar.yaml`.
- A GitHub module's `repo` uses `owner/repository` form and its `branch` is required. `revision` is optional: when missing during a build, Mortar resolves the branch head, writes that commit into the configuration, and then builds the pinned revision. GitHub modules may additionally set `recursive: true`. Tags are not supported.

The required top-level `output` field selects the build's single destination directory. Every module contributes files to this directory.

The optional module `prefix` is prepended to all of that module's destination paths. For example, with `output: dist` and `prefix: foo/bar`, module file `app/main.hoon` is written to `dist/foo/bar/app/main.hoon`. Prefixes are relative paths and cannot escape the output directory. An omitted prefix writes the module directly into the output root.

`root` changes the source root and is omitted from destination paths. For example, with `root: foo`, source file `foo/bar/baz.hoon` becomes `bar/baz.hoon` in the output.

`include` and `exclude` entries are relative to `root`. An entry selects an exact file or an entire directory. Shell-style patterns supported by Go's `path/filepath.Match` may also be used within one path segment, such as `lib/*.hoon`. An omitted `include` selects everything. Excludes are always applied after includes.

`priority` is optional and is consulted only when modules provide the same final destination file. Prefixes are applied before collisions are evaluated. If all colliding modules specify priorities, the highest value wins; equal highest priorities fail. If any colliding module omits its priority, the build fails before writing with a warning that lists every affected file and the modules missing priorities. Modules whose files do not collide never need a priority.

After every successful build, Mortar saves the SHA-256 hash of each generated file in the state directory. Before a later build changes the output, every tracked file that is still present must match its saved hash. A modified tracked file stops the entire build before anything is changed; a tracked file that was manually deleted is allowed.

Once the check succeeds, Mortar removes tracked files that the new build no longer produces, replaces tracked files whose generated contents changed, and recreates missing files that are still needed. Files whose path and hash are unchanged are left untouched. Untracked extra files remain in the output unless they collide with a path required by the new build; a differing collision stops the build before any changes. Mortar then atomically replaces the saved hash record with the new successful build. Mortar's `.mortar` directory and the configured output directory are automatically ignored when they sit inside a local module (notably with `path: .`).

## GitHub downloads and cache

Mortar resolves a branch to its current commit using GitHub's API when a revision is missing, writes the revision into the configuration, then downloads that commit's tarball directly from GitHub. Existing revisions skip ref resolution during builds. Both `archive.tar.gz` and its extracted tree are cached under:

```text
.mortar/github/<owner>/<repository>/<revision>/
.mortar/recursive/github/<owner>/<repository>/<revision>/<config-key>/
.mortar/builds/<output-key>/manifest.json
```

The manifest is keyed by the absolute output path, so separate `--output` values retain separate build histories beneath the same state directory. Cached pinned revisions can be reused offline. A missing revision is resolved from its branch during build and written to the configuration; `mortar update` explicitly advances existing revision pins. Set `GITHUB_TOKEN` to a GitHub token when accessing private repositories or to avoid low anonymous API rate limits.

## Recursive GitHub modules

A GitHub repository can itself be a Mortar project:

```yaml
output: dist

github application:
  repo: owner/application
  branch: main
  revision: 0123456789abcdef0123456789abcdef01234567
  recursive: true
  config: mortar.release.yaml
  root: desk
  include: [app, lib, mar, sur]
  priority: 10
```

For a recursive module, Mortar downloads and extracts the repository tarball normally and runs the repository's nested build. The optional `config` field selects the configuration file relative to the repository root; it defaults to `mortar.yaml`. This makes repositories with configurations such as `mortar.release.yaml` and `mortar.development.yaml` selectable by their consumers. Paths that escape the repository are rejected.

The nested build may fetch local or GitHub modules and may contain further recursive GitHub modules. No step invokes Git. Each nested GitHub declaration independently controls its own `recursive` and `config` settings.

Every nested configuration has exactly one output directory. Mortar treats that directory as the recursive module's source, then applies the outer module's `root`, `include`, `exclude`, and `prefix` settings before copying files to the outer output.

Recursive builds run in isolated workspaces under `.mortar/recursive`, keyed by repository, resolved revision, and selected config filename. This keeps canonical extracted tarballs pristine, retains nested download caches, and prevents two configs from the same commit from interfering. Dependency cycles are detected by repository, revision, and config and fail with an explicit error.

## Symlinks and safety

Symlinked files are copied as regular files. Symlinked directories are traversed and their files are copied under the symlink's destination path. The final desk contains no symlinks.

Resolved links must remain inside their module source. Archive paths and links are checked during extraction as well, preventing a downloaded repository from writing or copying files outside its cache directory. Special files such as devices and sockets are rejected when encountered.
