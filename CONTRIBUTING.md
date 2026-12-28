# Contributing to OKF-go

First off, thank you for taking the time to contribute! 🎉

This document outlines the guidelines and workflow for contributing to OKF-go. Following these instructions helps ensure a smooth, efficient process for everyone involved.

---

## 🛠️ Getting Started

### System Requirements

- Go `1.27` or higher

### Building the CLI Tool

Clone the repository and compile the binary:

```bash
# Build the binary locally
go build -o okf ./cmd/okf

# Verify installation
okf help
```

---

## 🛠️ Setting Up Your Development Environment

### Prerequisites

- **Go**: Version `1.27` or higher.
- **Jujutsu (`jj`)**: Recommended VCS for this repository (`brew install jj` on macOS). Plain Git remains supported via colocation.
- **Task**: The [Taskfile](https://taskfile.dev) runner is used to manage development workflows.
  - On macOS: `brew install go-task`
  - On Linux: `sh -c "$(curl --location https://taskfile.dev/install.sh)" -- -d`

### Local Setup

1. Fork the repository on GitHub.
2. Clone your fork locally with `jj` (creates a colocated `jj` + Git repo):

   ```bash
   jj git clone https://github.com/YOUR_USERNAME/okf.git
   cd okf
   ```

   _If you already have a Git clone, run `jj git init --colocate` inside it to enable `jj`. Plain `git clone https://github.com/YOUR_USERNAME/okf.git` also works if you are not using `jj`._

3. Initialize/verify Go dependencies:

   ```bash
   go mod download
   ```

---

## 💻 Developer Workflow

The project utilizes [Task](https://taskfile.dev) for local development and build orchestration. If you have `task` installed, you can use the following commands:

- **Build locally:** `task build` (compiles and outputs `./okf` with build metadata)
- **Run unit tests:** `task test`
- **Run lint checks:** `task lint`
- **Run micro-benchmarks:** `task benchmark`
- **Local cross-compilation:** `task cross-compile` (outputs multi-platform binaries to `dist/bin/`)
- **Check release status:** `task release:status` (inspects latest release tag, commit count, and commits since last release)
- **Tag for release:** `task tag -- v1.0.4` or `task tag:patch` / `task tag:minor` / `task tag:major` (creates and pushes annotated semver tag with safety checks)
- **Clean build directory:** `task clean`

If you don't have `task` installed, you can build manually via:

```bash
go build -o okf ./cmd/okf
```

Below is a detailed breakdown of the common commands.

### Vetting and Formatting

Before committing any changes, run the linter and formatter to check for stylistic and structural issues:

```bash
task lint
```

_Note: This runs `go vet` and checks that the code conforms to standard Go formatting rules._

### Local Compilation

Verify that the codebase compiles cleanly for your host operating system:

```bash
task build
```

This outputs the `okf` executable to the project root with the version set as `dev`.

### Local Cross-Compilation Check

If making changes to build or packaging systems, run:

```bash
task cross-compile
```

This builds binaries for all target architectures inside `dist/bin/`.

---

## 🧪 Testing the Codebase

Unit tests cover the parsing, validation, and assembly logic. Run the test suite:

```bash
go test ./... -v
```

If you have `task` installed, you can also run:

```bash
task test
```

---

## 📬 Submitting a Pull Request

With `jj` (recommended):

1. **Fetch & Start a Change**: Sync with `origin` and create a new change on top of `main`:

   ```bash
   jj git fetch
   jj new main
   ```

2. **Describe Changes**: Write a clear, concise description (e.g., `fixes #123`):

   ```bash
   jj describe -m "Add your change description"
   ```

3. **Create a Bookmark & Push**: Point a bookmark at your change and push it to GitHub:

   ```bash
   jj bookmark create feature/your-feature-name -r @
   jj git push --bookmark feature/your-feature-name
   ```

4. **Open a PR & Code Review**: Open a Pull Request (PR) against the `main` branch of the root repository. Address any review comments by updating your change and re-running `jj git push --bookmark feature/your-feature-name`.

_Using plain Git? Create a branch with `git checkout -b feature/your-feature-name`, commit your changes, push to your remote, and open a PR against `main`._

---

## 🚀 Automated Releasing

Releases are built, packaged, and published to GitHub automatically using [GoReleaser](https://goreleaser.com) and GitHub Actions whenever a new semantic version tag is pushed.

### 1. Inspecting Release Status

Before cutting a release, check the repository release status to see all commits merged since the previous release tag:

```bash
task release:status
```

### 2. Creating and Pushing a Release Tag (via Task)

The recommended way to trigger a release is using the `task` commands. These commands ensure your working tree is clean, enforce valid semantic versioning (`vMAJOR.MINOR.PATCH`), prevent accidental duplicate tags (protecting the immutable Go module proxy cache), and create annotated tags (`git tag -a`). They are `jj`-aware: when `.jj/` is present, `task release:status` inspects the nearest non-empty ancestor commit, and `task tag*` requires an empty working copy `@` (unless `FORCE=true`), tags `@-` with an annotated tag, and runs `jj git import` to keep `jj` in sync:

#### Automated Version Bumping

Automatically bump the version from the latest git tag and push to `origin`:

```bash
# Bump patch version (e.g., v1.0.3 -> v1.0.4) and push
task tag:patch

# Bump minor version (e.g., v1.0.3 -> v1.1.0) and push
task tag:minor

# Bump major version (e.g., v1.0.3 -> v2.0.0) and push
task tag:major
```

#### Specifying an Explicit Version

To tag an explicit version:

```bash
# Using CLI arguments after --
task tag -- v1.0.4

# Or using environment variables
TAG=v1.0.4 task tag
```

#### Optional Flags & Configuration

- **Custom annotation message:** `MESSAGE="Release v1.0.4: feature summary" task tag:patch`
- **Dry run preview (do not create or push):** `DRY_RUN=true task tag:patch`
- **Create local tag only (skip push):** `PUSH=false task tag -- v1.0.4`
- **Push an existing local tag to origin:** `task tag:push -- v1.0.4` (or `task tag:push` for latest tag)
- **Bypass uncommitted changes check:** `FORCE=true task tag:patch`

### 3. Manual Tagging (Alternative)

If you do not have `task` installed, you can create and push an annotated tag manually with git:

```bash
git tag -a v1.0.4 -m "Release v1.0.4"
git push origin v1.0.4
```

### 4. GitHub Actions CI/CD Pipeline

Once the tag is pushed to `origin`, the **Release** GitHub Action workflow (`.github/workflows/release.yml`) will automatically run, compile the code for all major target operating systems/architectures, package them into archives, and publish a new GitHub Release with release notes and checksums.

---

## 📈 Benchmarks

OKF ships micro-benchmarks for its core hot paths. Please ensure you do not introduce performance regressions when contributing to the following packages: `parser`, `assembly`, `validator`.

```bash
task benchmark
```

For a full guide on interpreting results, detecting regressions with `benchstat`, and profiling, see [PERFORMANCE.md](PERFORMANCE.md).

---

## 📝 Code Guidelines

- **Idiomatic Go**: Follow standard Go design patterns and idioms (see [Go Code Review Comments](https://github.com/golang/go/wiki/CodeReviewComments)).
- **Documentation**: Write clear comments for exported structs, interfaces, and functions.
- **Testing**: Every new feature or bug fix should be accompanied by relevant unit tests. Keep test coverage high.
