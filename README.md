<h1 align="center"><picture><source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/YashMahawa/cachezip/main/website/assets/logo-on-dark.svg"><img src="https://raw.githubusercontent.com/YashMahawa/cachezip/main/website/assets/logo.svg" width="380" alt="CacheZip"></picture></h1>

<p align="center">
  Your build caches are eating your disk. Shrink them <b>without deleting them</b>.<br>
  <code>node_modules</code> · Rust <code>target</code> · Gradle · Xcode · <code>.venv</code> · Docker images
</p>

<p align="center"><a href="https://cachezip.vexlor.dev"><b>cachezip.vexlor.dev</b></a></p>

https://github.com/user-attachments/assets/2b14c5ea-d91a-429b-ae97-f4a026cf186f

<p align="center">
  <a href="https://github.com/YashMahawa/cachezip/actions/workflows/ci.yml"><img src="https://github.com/YashMahawa/cachezip/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-FF4B2B.svg" alt="MIT license"></a>
  <img src="https://img.shields.io/badge/platform-linux%20%7C%20macos%20%7C%20windows-FF4B2B.svg" alt="Linux, macOS and Windows">
</p>

<p align="center"><img src="https://raw.githubusercontent.com/YashMahawa/cachezip/main/docs/demo.gif" width="860" alt="CacheZip finds five build caches of 572 MB, and one key packs them into 124 MB"></p>

```sh
curl -fsSL https://cachezip.vexlor.dev/install.sh | sh
cachezip
```

Every project, branch and AI agent worktree leaves gigabytes of build output behind. Cleaners delete it, and your next build starts from nothing. CacheZip keeps it, only smaller: folders you use stay usable, folders you forgot are packed away and come back with one key.

## Install

| | |
|---|---|
| Linux, macOS | `curl -fsSL https://cachezip.vexlor.dev/install.sh \| sh` |
| Windows (PowerShell) | `irm https://cachezip.vexlor.dev/install.ps1 \| iex` |
| Go | `go install github.com/YashMahawa/cachezip@latest` |
| npm | not published yet |

One program with nothing else to set up. No administrator rights, no account, no telemetry. The programs are also on the [releases page](https://github.com/YashMahawa/cachezip/releases).

## What it uses itself

| | |
|---|---|
| Disk | about 5 MB for the program (a 2 MB download), and under 100 KB of notes and settings |
| Memory while open | about 11 MB, and no processor time when you are not touching it |
| Memory while packing | 30 to 100 MB, depending on the folder, then it is given back |
| Optional background job | wakes every 30 minutes, usually for less than a second, with about 10 MB, and exits |

Your packed caches take space too, but less than the folders they replace. Measured on Linux; [details](docs/details.md#footprint-linux-2026-12-27).

## Use

Run `cachezip`, press `f`, look at the plan, say yes. Or go through the list yourself: select as many folders as you like, choose what to do, and carry on while the queue works. Mouse and keyboard both do everything.

Without the interface:

```sh
cachezip free            # shows what is worth doing
cachezip free --yes      # does it
cachezip compressed      # what is compressed, and whether it fits unpacked
cachezip restore <path>  # brings one back
cachezip run -- cargo build   # brings back what the build needs, then builds
```

## It suits your disk

| Disk | Folders you use | Folders you forgot |
|---|---|---|
| macOS (APFS), Windows (NTFS), Btrfs | compressed by the disk itself; tools notice nothing | packed into an archive, using almost no extra space on the way |
| ext4 and other Linux disks | left alone, or compressed through a [mount](docs/details.md#keep-compressed-on-ext4-and-other-linux-disks) (three small packages, no root to run) | packed into an archive |

`cachezip disk` says what yours can do. On a Mac, a 4.0 GB cargo cache became 1.5 GB, and an incremental build in it took 82 s instead of 77 s (one run).

## Is it safe?

That is most of the code.

- **A folder in use is left alone.** CacheZip checks for running builds, open files, programs working in the project, and anything written in the last minute.
- **Checked before anything goes.** Every packed file is read back and compared by SHA-256 before the original is removed, and again when it returns.
- **Interruptions are undone.** Stop it, close the terminal or kill it: the next run puts things back or finishes them.
- **It looks before it leaps.** What would not fit on the disk is refused before it starts.
- **Nothing is deleted unless you choose Delete**, and only what can be built again is offered for it.

What it cannot promise: a build that starts in the very instant its folder is swapped can fail once. In a stress test with one of the protections switched off, that happened to 2 of 197 builds; none gave a wrong result. Read the [details](docs/details.md#safety) before trusting any tool with your disk, this one included.

## For AI agents

Agents make the mess, so they can help clean it up. The introduction offers to teach the ones you have, and it is one line later on:

```sh
cachezip skill add all      # or: claude-code, codex, cursor, gemini, copilot, opencode, antigravity, others
```

That installs a short [skill](skill/SKILL.md) for each. Then ask "free some disk space". `cachezip skill` shows who has it, `cachezip skill remove all` takes it back, and Settings has the same list.

`cachezip mcp` serves everything over [MCP](https://modelcontextprotocol.io), and whatever deletes or moves data needs a confirmation:

```sh
claude mcp add cachezip -- cachezip mcp
```

Every command also takes `--json`.

## More

Superseded builds, duplicate caches across checkouts and Docker leftovers are listed under Suggestions. An optional background job keeps new files small. Everything else is in [docs/details.md](docs/details.md).

## How it is tested

[Every change](.github/workflows/ci.yml) runs the tests and a full round trip with real files on ext4 (through mounts), Btrfs, APFS and NTFS. Not covered: power loss, Podman, and long everyday use, since this is new. If something looks wrong, please [open an issue](https://github.com/YashMahawa/cachezip/issues).

## License

[MIT](LICENSE)
