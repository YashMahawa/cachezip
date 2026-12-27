---
name: cachezip
description: Check, compress, archive and restore developer build caches (target, node_modules, Gradle, DerivedData, .venv, cargo and Go caches) with the cachezip CLI or its MCP server, including superseded builds, duplicate caches and unused Docker images. Use when disk space is low, when asked about build cache sizes, or when a build fails because a cache folder was archived.
---

# cachezip

Always pass `--json`. Exit status: 0 done, 1 error, 2 bad arguments, 3 busy.

## Look first (changes no caches)

    cachezip list --json            # quick: measures only what changed (--fresh: everything, --cached: nothing)
    cachezip busy <path> --json

Fields: `path`, `size_bytes`, `estimated_saving_bytes`, `last_active`, `usage`, `mode`, `archived`, `measured_at`, `proof` (absent = not proven rebuildable).

## A build needs an archived folder

    cachezip restore <path> --json
    cachezip run -- cargo build     # restores what is needed, then builds

## Decompressing

    cachezip compressed --json      # what is compressed, size unpacked, whether it fits, space left after
    cachezip restore <path> --json  # any of them; Docker images: restore-image <id>

Check `fits` first. If `tight` is true, tell the user how little space would be left.

## Saving space

    cachezip disk --json            # what this disk can do, and packages that would help
    cachezip free --json            # the plan: what suits each cache; changes nothing
    cachezip free --yes --json      # does it; never deletes, skips what is in use

    cachezip compress <path>... --json   # files stay usable; run again for new ones
    cachezip archive <path> --json  # any filesystem; folder is gone until restored
    cachezip mode <path> compress|archive|leave

`compress` uses the disk's own compression on APFS, NTFS and Btrfs. On other Linux disks it mounts a compressed image at the same path (needs squashfs-tools, squashfuse and fuse-overlayfs); say so to the user first: reads are slower, and after a restart it must be mounted again. In `list` such caches have `compressed_mount`. If a cache holds only `NOT-MOUNTED-run-cachezip-mount`, run `cachezip mount`; never delete that file or write there. `restore` makes it a plain folder again.

`compress`, `archive`, `restore`, `clean`, `remove` and `mode` take several paths or ids.

`--in-place=true|false` on `archive` and `restore` controls whether space is freed as the work goes. In-place archive needs APFS, Btrfs or NTFS. If a restore was interrupted, run `restore` again.

## Other space to reclaim

    cachezip suggest --json         # old builds, duplicate caches, Docker leftovers
    cachezip remove <id> --yes      # delete one
    cachezip compress-image <id> --yes   # Docker: archive the image, then remove it
    cachezip restore-image <id>

Each entry has `kind`, `size_bytes`, `why`, `risk` ("rebuilds" or "check first") and `actions`. Docker volumes are never listed or touched.

## Settings

    cachezip settings --json
    cachezip settings <key> <value>
    cachezip settings folders|extra|ignore add|remove <dir>

## MCP

`cachezip mcp` serves the same operations on stdio. Tools that delete or move data take `confirm: true`; set it only after the user agreed. `advice` gives the suggested action for a cache and what to tell the user before each one.

## Rules

- Ask the user before `free --yes`, `archive`, `clean --yes`, `archive --unproven`, `remove`, `compress-image` or `schedule install`. For "check first" suggestions, say what the item is and why it was listed. State the path and size. Archive and restore delete the other copy permanently once checks pass.
- Exit 3 means something is using the folder, or wrote to it in the last minute. Wait and retry; never kill the process to get past it. Your own shell is ignored, but other processes running inside the project (including an agent or dev server) count as use.
- Never delete or move `*.cachezip-old` or `*.cachezip-restoring` folders by hand; they can hold the only copy. The next run, or `restore`, deals with them.
