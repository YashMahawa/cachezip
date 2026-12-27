# Design notes

The app is **CacheZip**, the command is `cachezip`.

## Existing tools (brief web check, 2026-12-27)
- kondo: finds and deletes build folders (with a GUI). Delete only, no compression.
- CompactGUI: Windows NTFS compression with a background watcher. Not build-cache aware.
- ClearDisk, TidyDisk and similar: cleaners, delete only.
- "Disk Steward", "Squish": nothing found about them, so no claims here.

Gap: cross-platform, build-aware, keep-and-compress, safe archive, CLI for agents.

## Design
- One Go binary. `internal/engine` does the work; CLI, TUI and MCP (`internal/mcp`) call the same functions, and settings are one table they all read.
- Detection is rule based; unknown folders are left alone. Each cache carries its proof of rebuildability.
- Busy check before every change and between batches: open files/cwd inside the cache, known build commands.
- Compress: afsctool/ditto (APFS), compact.exe XPRESS (NTFS), btrfs defragment (Btrfs), SquashFS layers under fuse-overlayfs (other Linux disks; no root, optional packages).
- Archive: 64 MB tar+zstd segments with a SHA-256 manifest, read back before anything is removed; in place optionally.
- Restore on demand: `cachezip run -- <cmd>` and an optional shell hook.
- Suggestions (old builds, duplicate caches, Docker) are only ever acted on after a review and a yes; several can be ticked.
- Nothing is preselected. Scheduler files are installed only when asked.

## Why our own terminal layer
Bubble Tea and Lip Gloss added about 0.9 MB to the binary and most of the idle memory (27-29 MB RSS). `internal/term` (about 300 lines) replaced them: the binary went from 5.5 to 4.9 MB and the idle TUI to 11 MB.

## TUI: taken from cliks, and changed
Taken: a plain line under each action, `?` shortcut sheet, mouse, the terminal's own colours.
Changed:
- The whole window is used: a list, the chosen item's facts and its actions, beside or under each other depending on the shape.
- Hover is a light tint and the cursor a stronger one, mixed from the terminal's own background, so both suit any theme.
- Several items can be ticked; an action says how many of them it applies to.
- One action is marked "suggested" for each cache, by use, disk and the user's preference.
- What could surprise someone later is said, and asked, in the review. "No" is the default.
- Colour is only for data: green is space that can be freed, yellow needs care, the accent is the cursor.
