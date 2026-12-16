# PR artifact

A pull request artifact is a Markdown or HTML document GitHub shows in the PR's **Artifacts** tab (public preview; GitHub grants access per user). It is the review's long form: the body stays the template's short summary, and the artifact carries what would bloat it.

## Content

Name it `review-guide`. Write it for a reviewer walking the diff, from what the branch actually changed:

- **Code tour**: the changed files in reading order, each with why it changed and what to check there.
- **Full evidence**: the complete test, benchmark, or console output the body's Evidence section only excerpts; before/after screenshots or a recording when the change is visual.
- **Diagrams** too large for the Summary.

Write Markdown by default. Write one self-contained HTML file only when interaction carries the point (a filterable report, a clickable prototype); HTML takes no attachments. Put the file in a `mktemp -d` directory outside the repo, so it never lands in a commit.

## Publish

Publish once the PR exists: use the PR URL the caller hands over, or `gh pr view --json url --jq .url` for the current branch. With no PR yet, publish right after it opens.

1. Check `gh extension list` shows `github/gh-pr-artifact`. If it does not, skip publishing and tell the user to run `gh extension install github/gh-pr-artifact`; the PR stands without the artifact.
2. Publish Markdown, with one `--attach` per screenshot or video:

   ```sh
   gh pr-artifact publish <pr-url> --name review-guide --body-file <dir>/review-guide.md \
     --attach <dir>/before.png --attach <dir>/after.png
   ```

   Reference each attachment in the Markdown by the same relative path you pass to `--attach` (`![Before](./before.png)`); the extension swaps in the uploaded URL. Images: PNG, JPG, GIF, WebP, or SVG up to 10 MB. Videos: MP4, MOV, or WebM up to 100 MB. At most 50 files.

   Publish HTML by file, naming it with `#`:

   ```sh
   gh pr-artifact publish <pr-url> '<dir>/review-guide.html#review-guide'
   ```

3. Publishing under an existing name of yours saves a new version, so a rerun after more commits updates the same artifact. The type is fixed at creation: switching an existing `review-guide` between Markdown and HTML fails, so keep its first type.

Done when publish reports `created` or `updated`; report the artifact URL, `<pr-url>/artifacts/<number>`. On `failed` or a nonzero exit, report the reason the extension printed (a missing preview grant shows up here) and leave the PR as it is.
