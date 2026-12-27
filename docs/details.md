# How CacheZip works, in detail

## Modes

| Mode | Where | What happens |
|---|---|---|
| Keep compressed | APFS, NTFS, Btrfs; other Linux disks through a mount | files stay usable; later runs compress new ones |
| Archive when idle | anywhere | after `idle-days` (14), packed to `tar.zst` and removed; `run` or `restore` brings it back |
| Leave alone | anywhere | never touched |
| Delete | proven rebuildable only | after a review screen or `--yes` |

### Keep compressed on ext4 and other Linux disks

These disks cannot compress files themselves, so CacheZip keeps the cache as a compressed SquashFS image and mounts it at the same path. Tools read it directly, without unpacking it all. New and changed files are written beside it as usual, and a later run compresses them into a small extra layer. No root is needed, but three small packages are:

    sudo pacman -S squashfs-tools squashfuse fuse-overlayfs     # names are similar elsewhere

Good to know before choosing it (the TUI says so too):

- Reading is slower than from a plain folder: 12,000 files already in memory took 0.65 s instead of 0.11 s. Builds are a little slower.
- After a restart the folder must be mounted again. The background job does it; otherwise run `cachezip mount`. Until then the folder holds only a file called `NOT-MOUNTED-run-cachezip-mount` and is read-only, so a build cannot quietly start over inside it.
- Hard-linked files become separate files. The image stores equal contents once, but restoring to a plain folder can take more room than before.
- Times are kept to the second. Cargo may rebuild a crate once if its source was edited in the same second as the last build.
- `restore` turns it back into a plain folder.

Build tools restore archives automatically only through `cachezip run -- ...` or the shell functions from `eval "$(cachezip hook bash)"`. `./gradlew`, IDEs and scripts that call tools by full path are not covered.

## Compressed, and back again

The Compressed page of the TUI (`cachezip compressed`) lists everything that is compressed: archives, mounted caches, folders the disk compresses, and archived Docker images. For each it shows the size now, the size unpacked, the free space left afterwards, and whether it fits. Several can be selected; it then says how many fit one after another. What does not fit is refused before anything starts.

`cachezip restore <path>` (or `decompress`) turns any of them back. On APFS and NTFS it expands the files where they are. Turning files back is not built for Btrfs.

## Suggestions

`cachezip suggest` (the second tab in the TUI) lists, and never touches without a yes:

- incremental build state and cargo profiles that newer builds have replaced;
- duplicate caches across checkouts of the same project;
- older versions of built apps, Gradle distributions and `~/.local/opt` builds (the two newest are kept);
- archives whose folder a build has made again since, and folders left over from such a clash;
- Docker: unused images, stopped containers and build cache. Volumes are never listed.

A Docker image can be deleted, or archived with `compress-image` and loaded back with `restore-image`. It is archived only if the archive is under 70% of the disk the image uses, is read back and checked, and only then is the image removed.

## Settings, TUI and agents

The first run asks six questions; nothing is saved until the end, and skipping keeps the defaults without installing anything. Settings has its own tab (`,`). The same settings are `cachezip settings`, and `cachezip mcp` serves every operation to agents, with `confirm: true` required for anything that deletes or moves data.

In the TUI, select several folders with Space, Shift+arrows, `a`, or by dragging over them, then choose one action for all of them. Work is queued: each row shows its progress, and you can go on selecting and adding more. `f` plans everything worth doing in one go. Everything can be clicked. Each action is reviewed first: what it touches, what to know beforehand, and questions such as whether the background job should look after it. The cursor starts on "No".

### Skills for agents

`cachezip skill add <agent>|all` writes `skills/cachezip/SKILL.md` into the agent's own folder: `~/.claude`, `~/.codex`, `~/.cursor`, `~/.gemini`, `~/.copilot`, `~/.config/opencode`, `~/.gemini/config` (Antigravity) or the shared `~/.agents` that Amp, Cline, Goose and others read. `all` means the agents found on this computer. A newer cachezip updates its own copies when you open it. A copy you changed is never replaced or removed.

## Scanning

Opening the app shows the last results at once and refreshes them behind the scenes. Every scan looks for new folders and recent source edits, but measures only caches that changed: those where an entry was added or replaced in the top three levels, as builds do. On a real home with 50 caches and 333,000 files that took 1.0 s instead of 2.6 s.

- A change deeper down can go unnoticed for up to 10 minutes (`reuse-minutes`; 0 always measures), or a day for a cache nobody wrote to for three days. `r` in the TUI and `list --fresh` measure everything. This affects the sizes shown, never what is safe to change: every action checks the real files.
- The background job does not scan your home; it looks only at folders you made a choice for.
- Worktrees of coding agents are included: `.claude/worktrees`, `.codex/worktrees`, `.cursor/worktrees` and `.worktrees`. A worktree's cache is suggested as a leftover only after two quiet days.

## Footprint (Linux, 2026-12-27)

About 5 MB of program. Idle TUI: 7 to 11 MB of memory and no CPU. A background check with nothing to do: 10 MB and 0.01 s of CPU. Its own notes and settings: under 100 KB.

| | Time | Peak memory |
|---|---|---|
| archive 227 MB in 12,000 files | 3.1 s | 29 MB |
| restore it | 2.7 s | 29 MB |
| keep it compressed through a mount | 4.1 s | 163 MB, in `mksquashfs` |
| archive 100,000 tiny files | 5.3 s | 99 MB |
| restore them | 5.4 s | 64 MB |

A mounted cache also keeps two or three helper processes, about 17 MB together.

## What gets deleted

After a successful check the other copy is deleted permanently, not moved to a trash: archiving removes the folder, restoring removes the archive. The check is a SHA-256 comparison of every file.

## In place

Archives are made of 64 MB segments. In place, each source segment is deleted as soon as its output is checked and on disk, so little free space is needed.

| | APFS, Btrfs, NTFS | ext4 and others |
|---|---|---|
| In-place archive | on | not available |
| In-place restore | on | on |

    cachezip settings in-place-archive on|off
    cachezip settings in-place-restore on|off

`--in-place=true|false` overrides one run; the TUI review screen has the same switch.

An interrupted in-place archive is put back by the next run. An interrupted in-place restore continues when you run `restore` again. Do not delete the `.cachezip-restoring` folder: it holds the only copy of what was already unpacked.

## Safety

- A folder is skipped while a build or install runs in its project or in a folder around it (for shared caches such as `~/.cargo/registry`: anywhere, and also when it cannot be told where), while anything has files open in it, or while a non-shell process runs in its project. If processes cannot be listed, it counts as busy.
- A folder is also skipped if anything in it was written in the last minute. This catches builds the process list cannot show, such as those in containers or virtual machines.
- An archive is not restored while a build runs in its project. If a build makes the folder again during a restore, both copies are kept and you are told.
- A small journal finishes or undoes interrupted steps.
- Folders with files hard-linked outside them (pnpm stores), nested git repositories, mount points, special files or other users' files are not archived.
- Archive mode keeps contents, permissions, symlinks, hard links and modification times. It does **not** keep extended attributes, ACLs, owner groups or creation times.
- A busy check cannot be atomic. A build that starts in the instant a folder is being swapped can fail and has to be run again. In a stress test with the one-minute rule switched off, `cargo build` ran 197 times against constant archiving, compressing and restoring: 2 builds failed this way, and no build gave a wrong result.
- If a build makes a folder again in that instant, the old one is kept beside it as `*.cachezip-old` and listed under suggestions.
- Btrfs compression unshares extents held by snapshots.

## Platform tools

macOS needs nothing: CacheZip writes the system's own compressed format itself, and checks each file by SHA-256 before it takes the place of the original. Hard-linked files are skipped. With `afsctool` installed (`brew install afsctool`) that is used instead: it packs a little tighter (LZFSE) and handles hard links. Windows uses `compact.exe`: XPRESS8K, or the older NTFS compression on drives without it. Btrfs needs `btrfs-progs`. Agents: see `skill/SKILL.md`.
