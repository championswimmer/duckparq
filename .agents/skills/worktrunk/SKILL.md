---
name: worktrunk
description: >-
  Mandatory for every repository task. Load first, then create an isolated
  worktree using Clove, Worktrunk, or plain Git in that fallback order.
---

# Mandatory Worktree Workflow

Use an isolated worktree for every task before investigating or changing the
repository. This applies to implementation, debugging, documentation,
infrastructure, reviews, and tests. Do not work directly in the primary
checkout.

## Tool Selection

Choose the first usable option below. Do not skip to a lower-priority option
when an earlier one is available and can manage this repository.

1. **Clove (preferred)**
   - Check with `command -v clove` and verify the repository is managed with
     `clove status`.
   - Run `clove guide` and follow the installed version's instructions.
   - Create the task clone with `clove new <task-branch> --json`.
   - Read the returned `path` and perform all work and validation there.
2. **Worktrunk**
   - If Clove is unavailable or cannot manage this repository, check with
     `command -v wt`.
   - Create a branch and worktree with
     `wt switch --create <task-branch> --base origin/main --no-cd --format json`.
   - Read the returned `worktree_path` and perform all work and validation there.
3. **Plain Git**
   - If neither Clove nor Worktrunk is available, create a branch and worktree
     with:
     `git worktree add -b <task-branch> <worktree-path> origin/main`.
   - Perform all work and validation at `worktree-path`.

Use `origin/main` as the default base unless the user specifies another ref.
Choose a short, unique branch name that describes the task. If the name
already exists, select a unique variant rather than overwriting it.

## Working Rules

- Start every task by loading this skill before loading or applying
  domain-specific skills.
- Keep all edits, generated files, commits, and tests inside the selected
  worktree.
- Do not modify or remove another agent's or user's worktree.
- Preserve the requested delivery target. When the user asks to update `main`,
  commit in the isolated worktree, update the primary checkout only after the
  work is verified, fast-forward `main`, and push it.
- Remove a worktree only when its work is complete and it is safe to clean up:
  `clove rm <clone>`, `wt remove <branch>`, or `git worktree remove <path>`.
