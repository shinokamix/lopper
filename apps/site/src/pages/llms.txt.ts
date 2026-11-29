import type { APIRoute } from "astro";

export const GET: APIRoute = ({ site }) => {
  const home = new URL("/", site).href;
  const notes = new URL("/notes", site).href;
  const scanJson = new URL("/scan-json", site).href;
  const repo = "https://github.com/shinokamix/lopper";
  const body = `# lopper

> lopper is a CLI and terminal UI that finds stale Git worktrees across repositories in the directories it scans, shows their disk usage and status, and removes the ones you no longer need.

lopper is not a worktree manager and does not create or switch worktrees. It scans your home and temporary directories, or the paths you pass, and finds linked, orphaned, moved and damaged worktrees made by hand or by coding agents such as Claude Code, Codex, Cursor, T3 Code, Orca and Paseo.

A worktree is safe to delete only when Git tracks it where it sits, it is not locked, \`git status\` is clean, no index flag hides edits, and its commits are in \`origin/HEAD\`, \`main\` or \`master\`, including after squash, rebase or cherry-pick. \`lopper rm\` refuses unsafe worktrees unless you pass \`--force\` and always keeps the branch. \`lopper rm --all-safe [path...]\` removes every safe worktree under the given directories for hooks and scheduled jobs.

## Docs

- [Home](${home}): installation, demo, commands and FAQ
- [What the notes mean](${notes}): each status note lopper reports and the Git command that resolves it
- [scan --json](${scanJson}): each field \`lopper scan --json\` prints, its type and when it is omitted

## Source

- [README](${repo}/blob/main/README.md): overview, install commands, usage and agent cleanup hooks
- [GitHub repository](${repo}): source code and issue tracker
- [Releases](${repo}/releases/latest): prebuilt binaries for macOS, Linux and Windows

## Optional

- [Contributing](${repo}/blob/main/CONTRIBUTING.md): architecture, build setup and test guide
- [License](${repo}/blob/main/LICENSE): MIT license
`;
  return new Response(body, {
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  });
};
