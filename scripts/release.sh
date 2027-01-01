#!/bin/sh
#
# Local one-command release for foxeditor-agent.
#
# Pushing a new vX.Y.Z tag triggers .github/workflows/release.yml. This script
# performs the local pre-release checks, rebuilds the Go Mobile XCFramework when
# its public API changed, pushes main and the tag, waits for the release
# workflow, verifies the assets, and syncs the Homebrew tap.
#
# The release workflow itself does not run tests and does not build the
# XCFramework; both are handled here.

set -eu

info() {
	printf '==> %s\n' "$*"
}

die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

usage() {
	cat <<'EOF'
Usage: sh scripts/release.sh [VERSION] [options]

VERSION is X.Y.Z or vX.Y.Z. When omitted, the next patch version after the
latest vX.Y.Z tag is used.

Options:
  -y, --yes             Do not ask for confirmation.
  --skip-tests          Skip make check (and make test-race with --race).
  --race                Also run make test-race.
  --skip-client         Do not rebuild/commit the XCFramework even when the
                        Go Mobile API changed.
  --no-tap              Do not trigger the Homebrew tap sync.
  --tap-repo OWNER/REPO Homebrew tap repository (default: foxterm/homebrew-tap).
  --dry-run             Run checks and print the plan without committing,
                        tagging, pushing, or publishing.
  -h, --help            Show this help.

The release requires a clean main branch, an authenticated gh CLI, and,
when agent/, internal/protocol/ or mobilebuild/ changed since the previous
tag, a full Xcode installation with matching gomobile/gobind.

Examples:
  sh scripts/release.sh                 # auto next patch, with confirmation
  sh scripts/release.sh -y              # auto next patch, no confirmation
  sh scripts/release.sh 0.4.0           # explicit version
  sh scripts/release.sh --dry-run       # inspect the planned release
EOF
}

repo_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$repo_root"

version=""
skip_tests=0
run_race=0
skip_client=0
no_tap=0
dry_run=0
assume_yes=0
tap_repo="${TAP_REPO:-foxterm/homebrew-tap}"

while [ "$#" -gt 0 ]; do
	case "$1" in
		-h|--help)
			usage
			exit 0
			;;
		-y|--yes)
			assume_yes=1
			;;
		--skip-tests)
			skip_tests=1
			;;
		--race)
			run_race=1
			;;
		--skip-client)
			skip_client=1
			;;
		--no-tap)
			no_tap=1
			;;
		--dry-run)
			dry_run=1
			;;
		--tap-repo)
			shift
			[ "$#" -gt 0 ] || die "--tap-repo requires OWNER/REPO"
			tap_repo=$1
			;;
		-*)
			die "unknown option: $1 (use --help)"
			;;
		*)
			[ -z "$version" ] || die "only one VERSION argument is allowed"
			version=$1
			;;
	esac
	shift
done

for tool in git gh make curl bash awk grep; do
	command -v "$tool" >/dev/null 2>&1 || die "required tool not found: $tool"
done
gh auth status >/dev/null 2>&1 || die "gh is not authenticated; run 'gh auth login'"
git remote get-url origin >/dev/null 2>&1 || die "git remote 'origin' is not configured"

branch=$(git symbolic-ref --short HEAD 2>/dev/null || true)
[ "$branch" = "main" ] || die "releases must be created from main (current: ${branch:-detached})"
if [ -n "$(git status --porcelain)" ]; then
	die "working tree is not clean; commit or stash changes before releasing"
fi

info "Fetching origin/main and tags..."
if ! git fetch origin main --tags; then
	die "git fetch failed"
fi
if ! git merge --ff-only origin/main; then
	die "main has diverged from origin/main; reconcile it before releasing"
fi

latest_tag=$(git tag --list 'v[0-9]*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -n 1 || true)
if [ -z "$version" ]; then
	[ -n "$latest_tag" ] || die "no numeric vX.Y.Z tag found; pass VERSION explicitly"
	latest=${latest_tag#v}
	major=${latest%%.*}
	rest=${latest#*.}
	minor=${rest%%.*}
	patch=${rest#*.}
	version=$(printf '%d.%d.%d' "$major" "$minor" "$((patch + 1))")
	info "Selected next patch version: $version"
else
	version=${version#v}
fi

if ! printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
	die "VERSION must be X.Y.Z (got: $version)"
fi
tag="v$version"

if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then
	die "tag already exists locally: $tag"
fi
if [ -n "$(git ls-remote --tags origin "refs/tags/$tag")" ]; then
	die "tag already exists on origin: $tag"
fi
if gh release view "$tag" >/dev/null 2>&1; then
	die "GitHub Release already exists: $tag"
fi
repo_slug=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
[ -n "$repo_slug" ] || die "could not resolve the GitHub repository"

prev_label=${latest_tag:-"(no previous tag)"}
need_client=0
if [ -z "$latest_tag" ]; then
	need_client=1
elif ! git diff --quiet "$latest_tag"..HEAD -- agent internal/protocol mobilebuild; then
	need_client=1
fi

info "Release version: $version"
info "Tag: $tag"
info "Commit: $(git rev-parse --short HEAD) on main"
if [ "$need_client" -eq 1 ]; then
	info "Go Mobile API changed since $prev_label; XCFramework rebuild is required"
else
	info "No Go Mobile API changes since $prev_label"
fi

if [ "$assume_yes" -ne 1 ] && [ "$dry_run" -ne 1 ]; then
	printf 'Proceed with release %s? [y/N] ' "$tag"
	read -r answer || answer=""
	case "$answer" in
		y|Y|yes|YES) ;;
		*)
			info "Aborted."
			exit 0
			;;
	esac
fi

if [ "$skip_tests" -eq 0 ]; then
	info "Running make check..."
	make check
	if [ "$run_race" -eq 1 ]; then
		info "Running make test-race..."
		make test-race
	fi
else
	info "Skipping tests (--skip-tests)"
fi
bash -n scripts/install.sh
bash -n scripts/render-homebrew-formula.sh

if [ "$dry_run" -eq 1 ]; then
	if [ "$need_client" -eq 1 ] && [ "$skip_client" -eq 0 ]; then
		info "dry-run: would rebuild the XCFramework and commit it if changed"
	elif [ "$need_client" -eq 1 ]; then
		info "dry-run: XCFramework rebuild would be skipped (--skip-client)"
	fi
	info "dry-run: would push main and create/push $tag"
	info "dry-run: would wait for the release workflow and verify the release assets"
	if [ "$no_tap" -eq 0 ]; then
		info "dry-run: would trigger the Homebrew tap sync in $tap_repo"
	fi
	exit 0
fi

if [ "$need_client" -eq 1 ]; then
	if [ "$skip_client" -eq 1 ]; then
		info "WARNING: skipping the XCFramework rebuild; the committed client SDK may be stale"
	else
		info "Rebuilding the XCFramework..."
		make client
		other_changes=$(git status --porcelain | grep -v ' dist/FoxEditorAgent.xcframework/' || true)
		if [ -n "$other_changes" ]; then
			printf '%s\n' "$other_changes" >&2
			die "make client changed files outside dist/FoxEditorAgent.xcframework"
		fi
		if [ -n "$(git status --porcelain -- dist/FoxEditorAgent.xcframework)" ]; then
			info "Committing the rebuilt XCFramework..."
			git add dist/FoxEditorAgent.xcframework
			git commit -m "chore(client): rebuild XCFramework for $tag"
		fi
	fi
fi

if [ -n "$(git status --porcelain)" ]; then
	die "working tree is not clean after the pre-release steps"
fi

info "Pushing main..."
git push origin main

info "Creating and pushing $tag..."
git tag -a "$tag" -m "FoxEditor Agent $tag"
git push origin "$tag"

commit_sha=$(git rev-parse HEAD)

info "Waiting for the release workflow..."
run_id=""
attempts=0
while [ "$attempts" -lt 150 ]; do
	run_id=$(gh run list --workflow=release.yml --commit "$commit_sha" --limit 1 --json databaseId --jq '.[0].databaseId' 2>/dev/null || true)
	case "$run_id" in
		""|null)
			run_id=""
			;;
		*)
			break
			;;
	esac
	sleep 2
	attempts=$((attempts + 1))
done
[ -n "$run_id" ] || die "the release workflow did not start"
info "Release workflow run: $run_id"
if ! gh run watch "$run_id" --exit-status; then
	die "the release workflow failed; inspect with: gh run view $run_id"
fi

info "Verifying the published release..."
draft=$(gh release view "$tag" --json isDraft --jq .isDraft)
prerelease=$(gh release view "$tag" --json isPrerelease --jq .isPrerelease)
[ "$draft" = "false" ] || die "release is a draft"
[ "$prerelease" = "false" ] || die "release is a prerelease"
assets=$(gh release view "$tag" --json assets --jq '.assets[].name')
for name in \
	foxeditor-agent-darwin-arm64.tar.gz \
	foxeditor-agent-darwin-arm64.tar.gz.sha256 \
	foxeditor-agent-darwin-amd64.tar.gz \
	foxeditor-agent-darwin-amd64.tar.gz.sha256 \
	foxeditor-agent-linux-arm64.tar.gz \
	foxeditor-agent-linux-arm64.tar.gz.sha256 \
	foxeditor-agent-linux-amd64.tar.gz \
	foxeditor-agent-linux-amd64.tar.gz.sha256 \
	foxeditor-agent.rb \
	VERSION \
	SHA256SUMS
do
	printf '%s\n' "$assets" | grep -Fxq "$name" || die "missing release asset: $name"
done
if ! remote_version=$(curl -fsSL "https://github.com/$repo_slug/releases/download/$tag/VERSION"); then
	die "could not read the release VERSION asset"
fi
[ "$remote_version" = "$version" ] || die "release VERSION is $remote_version, want $version"
info "Release verified: https://github.com/$repo_slug/releases/tag/$tag"

if [ "$no_tap" -eq 1 ]; then
	info "Skipping Homebrew tap sync (--no-tap)"
	exit 0
fi

tap_branch=$(gh repo view "$tap_repo" --json defaultBranchRef --jq .defaultBranchRef.name 2>/dev/null || true)
[ -n "$tap_branch" ] || tap_branch=main
before_run=$(gh run list --repo "$tap_repo" --workflow=sync-formula.yml --event workflow_dispatch --limit 1 --json databaseId --jq '.[0].databaseId' 2>/dev/null || true)
case "$before_run" in
	""|null) before_run="" ;;
esac
info "Triggering Homebrew tap sync in $tap_repo..."
if ! gh workflow run sync-formula.yml -R "$tap_repo"; then
	die "could not trigger the Homebrew tap sync"
fi
tap_run=""
attempts=0
while [ "$attempts" -lt 60 ]; do
	current_run=$(gh run list --repo "$tap_repo" --workflow=sync-formula.yml --event workflow_dispatch --limit 1 --json databaseId --jq '.[0].databaseId' 2>/dev/null || true)
	case "$current_run" in
		""|null)
			current_run=""
			;;
	esac
	if [ -n "$current_run" ] && [ "$current_run" != "$before_run" ]; then
		tap_run=$current_run
		break
	fi
	sleep 2
	attempts=$((attempts + 1))
done
[ -n "$tap_run" ] || die "the Homebrew tap sync did not start"
info "Homebrew tap sync run: $tap_run"
if ! gh run watch "$tap_run" --repo "$tap_repo" --exit-status; then
	die "the Homebrew tap sync failed; inspect with: gh run view $tap_run --repo $tap_repo"
fi

if ! formula=$(curl -fsSL "https://raw.githubusercontent.com/$tap_repo/$tap_branch/Formula/foxeditor-agent.rb"); then
	die "could not read the Homebrew formula"
fi
formula_version=$(printf '%s\n' "$formula" | awk '/^[[:space:]]*version / { value=$2; gsub(/"/, "", value); print value; exit }')
[ "$formula_version" = "$version" ] || die "Homebrew formula version is $formula_version, want $version"
info "Homebrew tap verified: $tap_repo ($version)"
