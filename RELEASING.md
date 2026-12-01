# Releasing

## Once

1. Create an npm account with two-factor sign-in turned on.
2. Set the package name everywhere, then rebuild (the guides are built into the program):
   ```bash
   scripts/set-npm-name.sh @your-username/db-work
   ```

## Each release

1. Put the new number in the `VERSION` file and add a heading for it in `CHANGELOG.md`. Everything else reads `VERSION`: the program, the build and npm scripts, the tests, CI and the install guides in the ZIP. A published version number can never be used again.
2. Test:
   ```bash
   go vet ./... && go test ./...
   scripts/build.sh
   python3 scripts/release_test.py "dist/db-work-$(cat VERSION)-linux-x64.zip"
   scripts/fixtures.sh env DB_WORK_BIN=dist/db-work go test -tags blackbox ./blackbox
   scripts/npm-pack.sh && python3 scripts/npm_test.py
   ```
3. Publish to npm:
   ```bash
   npm login
   scripts/npm-publish.sh
   ```
   It publishes the Linux and Windows program versions first (under the tags `linux-x64` and `win32-x64`) and the main package last, so `latest` only ever points at the main package.
4. Check from a clean machine: `npm install -g @athartools/db-work && db-work version`.
5. Publish the ZIPs and `SHA256SUMS` from `dist/` as a GitHub release. Pushing the tag `v` plus the number in `VERSION` (for example `v3.1.0`) makes `.github/workflows/release.yml` build a draft release; it stops if the tag and `VERSION` differ.

## Good to know

- A release can only be removed within 72 hours of publishing.
- Everything in the packages is public. `team/` is never packaged and stays out of the repository.
- Later, npm trusted publishing from GitHub Actions can replace `npm login` and adds a provenance badge.
