#!/usr/bin/env bash
# Cut a FlowCatalyst release from the flowcatalyst-go repo.
#
# Usage: scripts/release.sh <kind> <bump>
#   <kind>  release line: dev (the fcdev developer binary), ts, laravel, java,
#           go-sdk, fn-ts, fn-rust, fn-go, ingestor (the Camel ingest runtime),
#           ingestor-api (the API functions and extensions build against),
#           field-android, field-js, field-rn (the field JS packages, published
#           to their own git repositories), field-ios (the Swift package,
#           published to its own git repository)
#   <bump>  patch | minor | major | X.Y.Z[-suffix]
#
# The version source of truth is a per-line VERSION file, seeded from the Rust
# monorepo's current numbers so the Go repo continues the sequence (it does not
# restart at 0.0.1). The bump base is max(VERSION file, highest <prefix>/v* git
# tag) so a hand-cut tag can never collide with the next computed bump. On
# confirm this commits the bumped VERSION, tags <prefix>/vX.Y.Z, and pushes —
# the matching GitHub Actions workflow then builds and publishes the release.
set -euo pipefail

kind="${1:-}"
bump="${2:-}"

usage() {
	echo "usage: scripts/release.sh <dev|ts|laravel|java|go-sdk|fn-ts|fn-rust|fn-go|ingestor|ingestor-api|field-android|field-js|field-rn|field-ios> <patch|minor|major|X.Y.Z[-suffix]>" >&2
	exit 2
}
[ -n "$kind" ] && [ -n "$bump" ] || usage

# manifest (optional) is a package file whose "version" must track the tag:
# TS package.json only. Laravel/composer.json and fcdev have no such field
# (Packagist reads the tag; fcdev embeds cmd/fcdev/VERSION). manifest_pom is
# the Java SDK's pom.xml, whose <version> element must track the tag.
#
# The function SDKs add: manifest_toml (Cargo.toml, first top-level
# `version = "…"`), lock_npm (package-lock.json root version, two places) and
# lock_cargo (Cargo.lock entry for $lock_cargo_crate). The Go modules (go-sdk,
# fn-go) have none: a Go module is versioned purely by its tag; go_module names
# the module path its go.mod must declare (guarded below). fn-go is served from
# this repo's clients/fn-go/vX.Y.Z tags. go-sdk is published to its own repo
# (publish_go_sdk): this repo's go-sdk/vX.Y.Z tag marks the source, and
# scripts/publish-go-sdk.sh pushes one commit tagged vX.Y.Z to
# github.com/flowcatalyst/go-sdk.
#
# The field JS packages (field-js, field-rn) are installed from git, not a
# registry (git_pkg_dir/git_pkg_repo): before anything is committed the package
# is checked and packed from HEAD, and after the tag is pushed
# scripts/publish-git-package.sh pushes one commit, the packed package, tagged
# vX.Y.Z to its own repository.
#
# The Swift package (field-ios) is published the way the Go SDK is
# (git_tree_dir/git_tree_repo): this repo's field-ios/vX.Y.Z tag marks the
# source, and scripts/publish-git-subtree.sh pushes one commit, the directory as
# tagged, tagged vX.Y.Z to github.com/flowcatalyst/field-ios, where Swift
# Package Manager finds Package.swift at the root.
#
# The ingestor has two lines in one pom (manifest_pom_property, pom_property):
# ingestor, the runtime, is the <revision> property of ingestor/pom.xml, which
# every Maven module's version reads but the API's; ingestor-api, the API that
# functions and extensions compile against (ingestor-contract,
# ingestor-extension, function-api), is its <ingestor-api.version> property.
# Releasing one never moves the other. A runtime release is refused while the
# API's sources (api_dirs) differ from the newest ingestor-api/v* tag and
# ingestor/API_VERSION still names that tag: release the API first. Before any
# ingestor-api/v* tag exists the API is unreleased and the check is skipped.
# An ingestor-api release is refused while the new major is not the one
# FunctionApi.MAJOR and ExtensionApi.MAJOR say (api_majors).
#
# A line with no tag yet whose VERSION file already names the version asked for
# explicitly (ingestor-api's first release, 1.0.0) is tagged at HEAD as it is:
# nothing to bump, so no commit.
#
# RELEASE_DRY_RUN=1 runs every check and shows the bump diff, then reverts and
# exits without committing, tagging or pushing.
manifest=""
manifest_pom=""
manifest_pom_property=""
pom_property=""
api_dirs=""
api_majors=""
manifest_toml=""
lock_npm=""
lock_cargo=""
lock_cargo_crate=""
workflow=""
go_module=""
go_mod_file=""
publish_go_sdk=""
git_pkg_dir=""
git_pkg_repo=""
version_copy=""
git_tree_dir=""
git_tree_repo=""
fcdev_const=""
case "$kind" in
	dev)     prefix="fcdev";         version_file="cmd/fcdev/VERSION";             label="fcdev"; workflow="release-fcdev.yml" ;;
	ts)      prefix="typescript-sdk"; version_file="clients/typescript-sdk/VERSION"; label="typescript-sdk"; manifest="clients/typescript-sdk/package.json"; workflow="split-typescript-sdk.yml" ;;
	laravel) prefix="laravel-sdk";    version_file="clients/laravel-sdk/VERSION";    label="laravel-sdk"; workflow="split-laravel-sdk.yml" ;;
	java)    prefix="java-sdk";       version_file="clients/java-sdk/VERSION";       label="java-sdk"; manifest_pom="clients/java-sdk/pom.xml"; workflow="release-java-sdk.yml" ;;
	go-sdk)  prefix="go-sdk";         version_file="pkg/fcsdk/VERSION";             label="go-sdk"; go_module="github.com/flowcatalyst/go-sdk"; go_mod_file="pkg/fcsdk/go.mod"; publish_go_sdk=1 ;;
	fn-ts)   prefix="fn-ts-sdk";      version_file="clients/fn-ts/VERSION";         label="fn-ts-sdk"; manifest="clients/fn-ts/package.json"; lock_npm="clients/fn-ts/package-lock.json"; workflow="split-fn-ts-sdk.yml"; fcdev_const="fnTSSDKVersion" ;;
	fn-rust) prefix="fn-rust-sdk";    version_file="clients/fn-rust/VERSION";       label="fn-rust-sdk"; manifest_toml="clients/fn-rust/Cargo.toml"; lock_cargo="clients/fn-rust/Cargo.lock"; lock_cargo_crate="flowcatalyst-fn"; workflow="split-fn-rust-sdk.yml" ;;
	fn-go)   prefix="clients/fn-go";  version_file="clients/fn-go/VERSION";         label="fn-go-sdk"; go_module="github.com/flowcatalyst/flowcatalyst/clients/fn-go"; go_mod_file="clients/fn-go/go.mod"; fcdev_const="fnGoSDKVersion" ;;
	ingestor) prefix="ingestor";      version_file="ingestor/VERSION";              label="ingestor"; manifest_pom_property="ingestor/pom.xml"; pom_property="revision"; workflow="ingestor-release.yml"; api_dirs="ingestor/ingestor-contract/src/main ingestor/ingestor-extension/src/main ingestor/function-api/src/main" ;;
	ingestor-api) prefix="ingestor-api"; version_file="ingestor/API_VERSION";       label="ingestor-api"; manifest_pom_property="ingestor/pom.xml"; pom_property="ingestor-api.version"; workflow="none"; api_majors="ingestor/function-api/src/main/java/io/flowcatalyst/function/FunctionApi.java ingestor/ingestor-extension/src/main/java/io/flowcatalyst/ingestor/extension/ExtensionApi.java" ;;
	field-android) prefix="field-android"; version_file="clients/field-android/VERSION"; label="field-android"; workflow="release-field-android.yml" ;;
	field-js) prefix="field-js";      version_file="clients/field-js/VERSION";      label="field-js"; manifest="clients/field-js/package.json"; git_pkg_dir="clients/field-js"; git_pkg_repo="git@github.com:flowcatalyst/field-js.git" ;;
	field-rn) prefix="field-react-native"; version_file="clients/field-react-native/VERSION"; label="field-react-native"; manifest="clients/field-react-native/package.json"; git_pkg_dir="clients/field-react-native"; git_pkg_repo="git@github.com:flowcatalyst/field-react-native.git" ;;
	field-ios) prefix="field-ios";    version_file="clients/field-ios/VERSION";     label="field-ios"; git_tree_dir="clients/field-ios"; git_tree_repo="git@github.com:flowcatalyst/field-ios.git"; version_copy="clients/field-react-native/ios/FieldIos/VERSION" ;;
	*)       echo "✗ unknown release kind: $kind" >&2; usage ;;
esac

# RELEASE_GIT_PKG_REPO replaces the published repository URL (a test passes a local
# bare repository).
if [ -n "$git_pkg_repo" ] && [ -n "${RELEASE_GIT_PKG_REPO:-}" ]; then
	git_pkg_repo="$RELEASE_GIT_PKG_REPO"
fi
if [ -n "$git_tree_repo" ] && [ -n "${RELEASE_GIT_PKG_REPO:-}" ]; then
	git_tree_repo="$RELEASE_GIT_PKG_REPO"
fi

repo_root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repo_root"

if [ -n "$(git status --porcelain)" ]; then
	echo "✗ Working tree is dirty. Commit or stash first." >&2
	git status --short
	exit 1
fi

[ -f "$version_file" ] || { echo "✗ missing version file: $version_file" >&2; exit 1; }

# The Go modules (go-sdk, fn-go) are consumed through the Go module proxy,
# which resolves the module path to the repo URL and the tag prefix to the
# module's directory: a tag on a module whose path does not match the repo is
# permanently unfetchable (proxies cache it). Refuse until go.mod is right.
if [ -n "$go_module" ]; then
	have="$(awk '/^module[[:space:]]/ {print $2; exit}' "$go_mod_file")"
	if [ "$have" != "$go_module" ]; then
		echo "✗ $go_mod_file declares '$have'; it must be '$go_module'. See docs/releasing.md." >&2
		exit 1
	fi
	if [ -z "$publish_go_sdk" ] && [ "$prefix" != "${go_mod_file%/go.mod}" ]; then
		echo "✗ tag prefix '$prefix' must be the module directory '${go_mod_file%/go.mod}'." >&2
		exit 1
	fi
fi

clean_re='^[0-9]+\.[0-9]+\.[0-9]+$'
file_version="$(tr -d '[:space:]' < "$version_file")"

# Highest existing <prefix>/vX.Y.Z tag (plain semver only; pre-release tags are
# ignored for the max so they can't outrank a clean release).
tag_version="$(git tag --list "$prefix/v*" \
	| sed "s|^$prefix/v||" \
	| awk -F. '/^[0-9]+\.[0-9]+\.[0-9]+$/ { printf "%010d%010d%010d %s\n", $1, $2, $3, $0 }' \
	| sort -r | awk 'NR==1 {print $2}')"

# Bump base = max(VERSION file, highest tag).
current="$file_version"
if [ -n "$tag_version" ] && [[ "$file_version" =~ $clean_re ]] && [[ "$tag_version" =~ $clean_re ]]; then
	higher="$(printf '%s\n%s\n' "$file_version" "$tag_version" \
		| awk -F. '{ printf "%010d%010d%010d %s\n", $1, $2, $3, $0 }' \
		| sort -r | awk 'NR==1 {print $2}')"
	current="$higher"
	if [ "$higher" = "$tag_version" ] && [ "$tag_version" != "$file_version" ]; then
		echo "  VERSION file: $file_version (behind)"
		echo "  Highest tag:  $tag_version"
		echo "  ↑ bumping from the tag, not the file."
	fi
fi

case "$bump" in
	patch|minor|major)
		if [[ ! "$current" =~ $clean_re ]]; then
			echo "✗ Cannot auto-bump '$current' (has a prerelease suffix). Pass an explicit X.Y.Z." >&2
			exit 1
		fi
		;;
esac

case "$bump" in
	patch) new="$(echo "$current" | awk -F. -v OFS=. '{$3++; print}')" ;;
	minor) new="$(echo "$current" | awk -F. -v OFS=. '{$2++; $3=0; print}')" ;;
	major) new="$(echo "$current" | awk -F. -v OFS=. '{$1++; $2=0; $3=0; print}')" ;;
	*)
		if [[ "$bump" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
			new="$bump"
		else
			echo "✗ '$bump' is not patch|minor|major|X.Y.Z[-suffix]" >&2
			exit 1
		fi
		;;
esac

first_tag=""
if [ "$new" = "$current" ]; then
	# Never tagged, and the VERSION file already names the version asked for
	# (ingestor-api's 1.0.0): tag HEAD as it is.
	if [ -z "$tag_version" ] && [ "$bump" = "$file_version" ]; then
		first_tag=1
	else
		echo "✗ Computed version $new equals current. Nothing to bump." >&2
		exit 1
	fi
fi
if git rev-parse -q --verify "refs/tags/$prefix/v$new" >/dev/null; then
	echo "✗ Tag $prefix/v$new already exists." >&2
	exit 1
fi
# ingestor: the runtime's release leaves the API's version alone, so it must not
# carry API changes under a version already released. Compared with the newest
# ingestor-api/vX.Y.Z tag; with none the API is unreleased and nothing is checked.
if [ -n "$api_dirs" ]; then
	api_tag="$(git tag --list "ingestor-api/v*" \
		| sed "s|^ingestor-api/v||" \
		| awk -F. '/^[0-9]+\.[0-9]+\.[0-9]+$/ { printf "%010d%010d%010d %s\n", $1, $2, $3, $0 }' \
		| sort -r | awk 'NR==1 {print $2}')"
	api_file="$(tr -d '[:space:]' < ingestor/API_VERSION)"
	if [ -z "$api_tag" ]; then
		echo "  ingestor-api: no ingestor-api/v* tag yet, so the API's sources are not checked."
		echo "  Tag the API once: make release-ingestor-api BUMP=$api_file"
	else
		# shellcheck disable=SC2086 # api_dirs is a list of paths
		api_changed="$(git diff --name-only "refs/tags/ingestor-api/v$api_tag" HEAD -- $api_dirs)"
		if [ -n "$api_changed" ] && [ "$api_file" = "$api_tag" ]; then
			echo "✗ The ingestor API's sources changed since ingestor-api/v$api_tag, and ingestor/API_VERSION still says $api_tag:" >&2
			echo "$api_changed" | sed -n '1,20s/^/    /p' >&2
			echo "  Release the API first, then the runtime:" >&2
			echo "    make release-ingestor-api BUMP=minor   something was added; what was built for $api_tag still runs" >&2
			echo "    make release-ingestor-api BUMP=major   something existing changed or went; move FunctionApi.MAJOR and ExtensionApi.MAJOR first" >&2
			echo "    make release-ingestor-api BUMP=patch   the classes changed but not what they offer (a fix, a comment)" >&2
			echo "  See ingestor/README.md, \"The API's version\"." >&2
			exit 1
		fi
	fi
fi
# ingestor-api: the major the API's code declares (FunctionApi.MAJOR,
# ExtensionApi.MAJOR) is the major being released; a jar declares it and the
# runtime checks it.
if [ -n "$api_majors" ]; then
	new_major="${new%%.*}"
	for f in $api_majors; do
		have="$(awk '/public static final int MAJOR = [0-9]+;/ { gsub(/[^0-9]/, ""); print; exit }' "$f")"
		if [ "$have" != "$new_major" ]; then
			echo "✗ $f says MAJOR = ${have:-nothing}, and $label $new is major $new_major. Change it in the commit that changes the API, then release." >&2
			exit 1
		fi
	done
fi
# go-sdk: the published repo must be reachable and must not have the version
# yet, before anything is committed here.
if [ -n "$publish_go_sdk" ]; then
	published="$(git ls-remote git@github.com:flowcatalyst/go-sdk.git "refs/tags/v$new")" || {
		echo "✗ cannot reach git@github.com:flowcatalyst/go-sdk.git. Create the repository (empty) and check your access." >&2
		exit 1
	}
	if [ -n "$published" ]; then
		echo "✗ github.com/flowcatalyst/go-sdk already has v$new." >&2
		exit 1
	fi
fi
# field-js/field-rn: the published repo must be reachable and must not have the
# version yet, and the package must pass its checks and pack, before anything
# is committed here.
if [ -n "$git_pkg_repo" ]; then
	published="$(git ls-remote "$git_pkg_repo" "refs/tags/v$new")" || {
		echo "✗ cannot reach $git_pkg_repo. Create the repository (empty) and check your access." >&2
		exit 1
	}
	if [ -n "$published" ]; then
		echo "✗ $git_pkg_repo already has v$new." >&2
		exit 1
	fi
	PUBLISH_CHECK_ONLY=1 scripts/publish-git-package.sh "$git_pkg_dir" HEAD "$new" "$git_pkg_repo"
fi
# field-ios: the published repo must be reachable and must not have the version
# yet, and the package must build (where a Swift toolchain is installed), before
# anything is committed here.
if [ -n "$git_tree_repo" ]; then
	published="$(git ls-remote "$git_tree_repo" "refs/tags/v$new")" || {
		echo "✗ cannot reach $git_tree_repo. Create the repository (empty) and check your access." >&2
		exit 1
	}
	if [ -n "$published" ]; then
		echo "✗ $git_tree_repo already has v$new." >&2
		exit 1
	fi
	PUBLISH_CHECK_ONLY=1 scripts/publish-git-subtree.sh "$git_tree_dir" HEAD "$new" "$git_tree_repo"
fi

echo ""
if [ -n "$first_tag" ]; then
	echo "  $label: $new, its first tag"
else
	echo "  $label: $current → $new"
fi
echo ""

printf '%s\n' "$new" > "$version_file"

# Keep the package manifest's version in lockstep (TS only). POSIX
# [[:space:]] (not \s) so this works on macOS BSD awk as well as gawk.
if [ -n "$manifest" ]; then
	awk -v new="$new" '
		/^[[:space:]]*"version":[[:space:]]*"[^"]+",?[[:space:]]*$/ && !done {
			sub(/"version":[[:space:]]*"[^"]+"/, "\"version\": \"" new "\"")
			done=1
		}
		{print}
	' "$manifest" > "$manifest.tmp" && mv "$manifest.tmp" "$manifest"
	if ! grep -q "\"version\": \"$new\"" "$manifest"; then
		echo "✗ Failed to update version in $manifest. Reverting." >&2
		git checkout -- "$version_file" "$manifest"
		exit 1
	fi
fi

# Keep the Maven pom's <version> in lockstep (Java only). Only the first
# <version> element — the project's own — is rewritten.
if [ -n "$manifest_pom" ]; then
	awk -v new="$new" '
		/<version>[^<]+<\/version>/ && !done {
			sub(/<version>[^<]+<\/version>/, "<version>" new "</version>")
			done=1
		}
		{print}
	' "$manifest_pom" > "$manifest_pom.tmp" && mv "$manifest_pom.tmp" "$manifest_pom"
	if ! grep -q "<version>$new</version>" "$manifest_pom"; then
		echo "✗ Failed to update version in $manifest_pom. Reverting." >&2
		git checkout -- "$version_file" "$manifest_pom"
		exit 1
	fi
fi

# The ingestor's parent pom: a property carries the line's version (<revision>
# for the runtime, <ingestor-api.version> for the API). Only the first element
# of that name, the property itself, is rewritten; the other line's is left alone.
if [ -n "$manifest_pom_property" ]; then
	awk -v new="$new" -v opening="<$pom_property>" -v closing="</$pom_property>" '
		!done && (i = index($0, opening)) > 0 && (j = index($0, closing)) > i {
			$0 = substr($0, 1, i - 1 + length(opening)) new substr($0, j)
			done = 1
		}
		{print}
	' "$manifest_pom_property" > "$manifest_pom_property.tmp" && mv "$manifest_pom_property.tmp" "$manifest_pom_property"
	if ! grep -qF "<$pom_property>$new</$pom_property>" "$manifest_pom_property"; then
		echo "✗ Failed to update <$pom_property> in $manifest_pom_property. Reverting." >&2
		git checkout -- "$version_file" "$manifest_pom_property"
		exit 1
	fi
fi

# Cargo.toml: the first top-level `version = "…"` is the [package] one.
if [ -n "$manifest_toml" ]; then
	awk -v new="$new" '
		/^version[[:space:]]*=[[:space:]]*"[^"]+"/ && !done {
			sub(/"[^"]+"/, "\"" new "\"")
			done=1
		}
		{print}
	' "$manifest_toml" > "$manifest_toml.tmp" && mv "$manifest_toml.tmp" "$manifest_toml"
	if ! grep -q "^version = \"$new\"" "$manifest_toml"; then
		echo "✗ Failed to update version in $manifest_toml. Reverting." >&2
		git checkout -- "$version_file" "$manifest_toml"
		exit 1
	fi
fi

# package-lock.json: the root version appears twice (top level, and under
# packages[""]); dependency entries sit deeper so the indent tells them apart.
if [ -n "$lock_npm" ]; then
	awk -v new="$new" '
		/^  "version": "[^"]+",?[[:space:]]*$/ && !a { sub(/"version": "[^"]+"/, "\"version\": \"" new "\""); a=1 }
		/^      "version": "[^"]+",?[[:space:]]*$/ && a && !b { sub(/"version": "[^"]+"/, "\"version\": \"" new "\""); b=1 }
		{print}
	' "$lock_npm" > "$lock_npm.tmp" && mv "$lock_npm.tmp" "$lock_npm"
	if [ "$(grep -c "\"version\": \"$new\"" "$lock_npm")" -lt 2 ]; then
		echo "✗ Failed to update version in $lock_npm. Reverting." >&2
		git checkout -- "$version_file" "$manifest" "$lock_npm"
		exit 1
	fi
fi

# Cargo.lock: the crate's own [[package]] entry (name line, then version).
if [ -n "$lock_cargo" ]; then
	awk -v new="$new" -v crate="$lock_cargo_crate" '
		$0 == "name = \"" crate "\"" { hit=1; print; next }
		hit && /^version = "/ { print "version = \"" new "\""; hit=0; next }
		{print}
	' "$lock_cargo" > "$lock_cargo.tmp" && mv "$lock_cargo.tmp" "$lock_cargo"
	if ! grep -A1 "^name = \"$lock_cargo_crate\"" "$lock_cargo" | grep -q "^version = \"$new\""; then
		echo "✗ Failed to update version in $lock_cargo. Reverting." >&2
		git checkout -- "$version_file" "$manifest_toml" "$lock_cargo"
		exit 1
	fi
fi

# fcdev's `fn init` templates pin the released function SDKs; keep its constant in step
# (TestFnSDKVersionsMatchVersionFiles fails otherwise).
fn_versions=""
if [ -n "$fcdev_const" ]; then
	fn_versions="cmd/fcdev/fn_sdk_versions.go"
	sed -E "s/^([[:space:]]*$fcdev_const = )\"[^\"]*\"/\1\"$new\"/" "$fn_versions" > "$fn_versions.tmp" && mv "$fn_versions.tmp" "$fn_versions"
	if ! grep -Eq "^[[:space:]]*$fcdev_const = \"$new\"" "$fn_versions"; then
		echo "✗ Failed to update $fcdev_const in $fn_versions. Reverting." >&2
		git checkout -- "$version_file" "$manifest" "$lock_npm" "$fn_versions"
		exit 1
	fi
fi

# field-ios: the React Native package carries a copy of the sources and of this VERSION
# (clients/field-react-native/ios/FieldIos, checked byte for byte by its tests), so the
# copy of VERSION moves in the same commit. The sources are synced when they change
# (pnpm sync:field-ios), not here.
if [ -n "$version_copy" ]; then
	cp "$version_file" "$version_copy"
fi

touched="$manifest $manifest_pom $manifest_pom_property $manifest_toml $lock_npm $lock_cargo $fn_versions $version_copy"

# A first tag of the version the files already name changes no file: one that
# would is not that, and is refused.
if [ -n "$first_tag" ] && ! git diff --quiet -- "$version_file" $touched; then
	git --no-pager diff -U0 -- "$version_file" $touched >&2
	git checkout -- "$version_file" $touched
	echo "✗ $version_file says $new, but the files above do not. Make them agree in a commit, then release. Reverted." >&2
	exit 1
fi

if [ -n "$first_tag" ]; then
	action="tag HEAD ($(git rev-parse --short HEAD)) $prefix/v$new without a commit ($version_file already says $new)"
	prompt="Tag HEAD $prefix/v$new and push? [y/N] "
else
	git --no-pager diff --stat -- "$version_file" $touched
	echo ""
	action="commit '$label v$new', tag $prefix/v$new"
	prompt="Commit '$label v$new', tag $prefix/v$new, and push? [y/N] "
fi
if [ "${RELEASE_DRY_RUN:-}" = "1" ]; then
	git --no-pager diff -U0 -- "$version_file" $touched
	git checkout -- "$version_file" $touched
	echo "Dry run: would $action, and push. Reverted."
	exit 0
fi
if [ "${RELEASE_ASSUME_YES:-}" = "1" ]; then confirm=y; else
	read -r -p "$prompt" confirm || confirm="n"
fi
case "$confirm" in
	y|Y|yes|YES) ;;
	*) echo "Aborted. Reverting."; git checkout -- "$version_file" $touched; exit 1 ;;
esac

if [ -z "$first_tag" ]; then
	git add -- "$version_file" $touched
	git commit -m "$label v$new"
fi
git tag "$prefix/v$new"
git push origin HEAD "$prefix/v$new"
if [ -n "$publish_go_sdk" ]; then
	scripts/publish-go-sdk.sh "$prefix/v$new" "$new" || {
		echo "✗ Tagged $prefix/v$new here, but publishing to github.com/flowcatalyst/go-sdk failed. Fix it and rerun: scripts/publish-go-sdk.sh $prefix/v$new $new" >&2
		exit 1
	}
fi
if [ -n "$git_pkg_repo" ]; then
	scripts/publish-git-package.sh "$git_pkg_dir" "$prefix/v$new" "$new" "$git_pkg_repo" || {
		echo "✗ Tagged $prefix/v$new here, but publishing to $git_pkg_repo failed. Fix it and rerun: scripts/publish-git-package.sh $git_pkg_dir $prefix/v$new $new $git_pkg_repo" >&2
		exit 1
	}
fi
if [ -n "$git_tree_repo" ]; then
	scripts/publish-git-subtree.sh "$git_tree_dir" "$prefix/v$new" "$new" "$git_tree_repo" || {
		echo "✗ Tagged $prefix/v$new here, but publishing to $git_tree_repo failed. Fix it and rerun: scripts/publish-git-subtree.sh $git_tree_dir $prefix/v$new $new $git_tree_repo" >&2
		exit 1
	}
fi

echo ""
echo "✓ Released $label v$new"
if [ -n "$go_module" ]; then
	echo "  Consume:  go get $go_module@v$new (module proxy; no workflow)"
elif [ -n "$git_pkg_repo" ]; then
	name="$(node -p "require('./$git_pkg_dir/package.json').name")"
	gh_path="${git_pkg_repo#git@github.com:}"
	echo "  Consume:  \"$name\": \"github:${gh_path%.git}#v$new\" (no workflow, no registry)"
elif [ -n "$git_tree_repo" ]; then
	gh_path="${git_tree_repo#git@github.com:}"
	echo "  Consume:  .package(url: \"https://github.com/${gh_path}\", from: \"$new\") (Swift Package Manager; no workflow)"
elif [ "$workflow" = "none" ]; then
	echo "  Consume:  the $prefix/v$new tag (no workflow publishes it)"
else
	echo "  Workflow: https://github.com/flowcatalyst/flowcatalyst/actions/workflows/${workflow:-release-$prefix.yml}"
	[ "$kind" = "dev" ] && echo "  Image:    https://github.com/flowcatalyst/flowcatalyst/actions/workflows/release-fc-server-image.yml (ghcr.io/flowcatalyst/fc-server)"
	[ "$kind" = "dev" ] && echo "  Image:    https://github.com/flowcatalyst/flowcatalyst/actions/workflows/release-fcdev-image.yml (ghcr.io/flowcatalyst/fcdev)"
fi
# A line no workflow publishes has no GitHub Release page.
if [ "$workflow" != "none" ]; then
	echo "  Release:  https://github.com/flowcatalyst/flowcatalyst/releases/tag/$prefix/v$new"
fi
