---
name: worktrees
description: >-
  Mandatory for every task; create an isolated worktree with Clove, Worktrunk,
  or Git in that order.
---

# Mandatory Worktree Workflow

Before starting any task, create a separate branch/worktree from `origin/main`
(or the user's specified base) using the first available tool:

1. **Clove:** run `clove guide`, then
   `clove new <task-branch> --json`; work from the returned `path`.
2. **Worktrunk:** run
   `wt switch --create <task-branch> --base origin/main --no-cd --format json`;
   work from the returned `worktree_path`.
3. **Git:** run
   `git worktree add -b <task-branch> <worktree-path> origin/main`, then work
   from that path.

Keep all edits and validation in that worktree. Never remove a worktree you
did not create.
