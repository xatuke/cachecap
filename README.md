# cachecap

cachecap helps you keep free space on the disk of your computer. It has two functions for developers:

- **Limits for caches:** You set a maximum size for each language. cachecap keeps the packages and builds that you use most, and deletes the other files first.
- **Clean up:** You select other large items, and cachecap clears them one time. Examples are `node_modules`, worktrees of coding agents, Docker images, simulators, emulators, app caches, and AI models.

Package managers keep a copy of each package that they download. Build tools and coding agents keep the files that they make. If you start many projects, your disk fills with files that you do not use again.

![The downloads tab of cachecap, with a limit for each language](docs/screenshots/downloads.png)

The pictures in this file show example data.

## Functions

cachecap has three tabs:

| Tab | Contents | How it operates |
|---|---|---|
| **downloads** | Packages that package managers downloaded | You set a limit for each language. |
| **builds** | Files that build tools made | You set a limit for each language. |
| **clean up** | Other large folders, for example `node_modules`, Docker images, and simulators | You select the items and clear them one time. |

- cachecap does not delete files until you tell it to.
- cachecap does not send data from your computer.

## Requirements

- macOS or Linux.
- A terminal window of 60 columns by 15 rows, or larger.
- Go version 1.26 or newer, if you install cachecap with Go.

## Install cachecap

Use one of these two procedures.

### Install with Go

1. Install [Go](https://go.dev/dl/), version 1.26 or newer.
2. Enter this command:

   ```sh
   go install github.com/xatuke/cachecap@latest
   ```

3. Make sure that your `PATH` contains the folder `~/go/bin`.
4. Start cachecap:

   ```sh
   cachecap
   ```

### Install without Go

1. Find the file for your computer:

   | Computer | File |
   |---|---|
   | Mac with an Apple processor | `cachecap-darwin-arm64.tar.gz` |
   | Mac with an Intel processor | `cachecap-darwin-amd64.tar.gz` |
   | Linux, ARM | `cachecap-linux-arm64.tar.gz` |
   | Linux, Intel or AMD | `cachecap-linux-amd64.tar.gz` |

2. Download the file. If necessary, change the file name in this command:

   ```sh
   curl -fsSL https://github.com/xatuke/cachecap/releases/latest/download/cachecap-darwin-arm64.tar.gz | tar -xz
   ```

3. Move the program to a folder in your `PATH`:

   ```sh
   sudo mkdir -p /usr/local/bin
   sudo mv cachecap /usr/local/bin/
   ```

4. Start cachecap:

   ```sh
   cachecap
   ```

### Remove cachecap

1. Stop the automatic trim:

   ```sh
   cachecap schedule off
   ```

2. Delete the program:

   ```sh
   rm "$(command -v cachecap)"
   ```

   If the program is in `/usr/local/bin`, put `sudo` before `rm`.

3. Delete the settings and the records:

   ```sh
   rm -r ~/.config/cachecap ~/.local/state/cachecap
   ```

## Set your first limits

To trim a cache is to delete files from it until its size is below the limit.

1. Start cachecap. It measures your caches and shows them on a map.
2. Press `a`. cachecap calculates a limit for each language from your projects.
3. Press `↑` or `↓` to select a language.
4. Press `←` or `→` to change its limit. The map shows the files that a trim will delete.
5. Press `t`. cachecap shows the quantity of data that it will delete.
6. Press `y` to start the trim.
7. Press `tab` to go to the next tab.
8. To trim automatically at intervals of 6 hours, press `b`.

cachecap keeps your limits only after you press `s` or do a trim.

### The map

- Each language has an area on the map. A larger area is a larger cache.
- Bright colors show packages that you use frequently.
- Dark blue shows packages that you did not use for a long time.
- Dots show files that a trim will delete.

### The next 8 weeks

Press `w` to see an estimate of the cache size for the next 8 weeks. The blue line shows the size without limits. The orange area shows the size with your limits.

![The estimate for the next 8 weeks, with and without limits](docs/screenshots/next-8-weeks.png)

The estimate uses the downloads of the last 8 weeks. If your caches are new, the estimate is not accurate.

## Clear other large folders

The **clean up** tab has no limits, and the automatic trim does not change it.

![The clean up tab, with a group for each type of folder](docs/screenshots/clean-up.png)

> [!CAUTION]
> Read the list of selected items before you clear them. You cannot get these files back from cachecap.

1. Press `tab` until you see the **clean up** tab.
2. Press `↑` or `↓` to select a group.
3. Press `enter` to see the items in the group.
4. Press `space` to select an item. Press `p` to select all the items of one project.
5. Press `t`, and read the list.
6. Press `y` to clear the items.

![Folders of coding agents, with three items selected](docs/screenshots/agents.png)

| Group | Contents |
|---|---|
| `node_modules` | The `node_modules` folder of each project, and the caches of Next.js, Nuxt, SvelteKit, Turborepo, Parcel, and Angular |
| `agents` | Git worktrees, copies of repositories, and temporary folders of coding agents |
| `docker` | The build cache, images that no container uses, and stopped containers |
| `xcode` | Simulators, simulator systems, and debug files from devices |
| `android` | Emulators, and emulator systems |
| `apps` | Caches larger than 50 MB in `~/Library/Caches` and `~/.cache` |
| `models` | Models from Hugging Face, Ollama, LM Studio, PyTorch, and Whisper |

To find worktrees, cachecap reads folder names from the conversations of your coding agents. It can read the conversations of Claude Code, Codex, Antigravity, Gemini, opencode, Cursor, Copilot, and 15 other agents.

### Items that you cannot select

The list shows the cause for each of these items:

- Work that is only in that folder, for example changed files, stashes, and commits that are not on a server.
- Items that a program uses at this time, or that you used in the last 24 hours.
- A `node_modules` folder that is in Git, or that a JavaScript program uses.
- Locked worktrees, Docker volumes, simulators that are on, and Android systems that an emulator uses.

### Items that you must select one at a time

If you select a group, cachecap does not select these items. Open the group, and select each item.

- Items with data that you cannot download again, for example the apps in a simulator.
- A `node_modules` folder without a lockfile, because you cannot get the same versions again.
- A `node_modules` folder that you used in the last 24 hours.

## Commands

You can also use cachecap in scripts:

| Command | Function |
|---|---|
| `cachecap` | Open the map. |
| `cachecap status` | Show the size and the limit of each cache. |
| `cachecap limit go 15GB` | Set a limit for downloads. |
| `cachecap limit go builds 10GB` | Set a limit for builds. |
| `cachecap limit total 40GB` | Set a limit for all the languages together. |
| `cachecap limit go none` | Remove a limit. |
| `cachecap plan` | Show the files that a trim will delete, and the cause. |
| `cachecap trim` | Delete files until each cache is below its limit. |
| `cachecap list node` | Show the packages of one language. The packages that you use most are first. |
| `cachecap clean` | Show the contents of the **clean up** tab. |
| `cachecap schedule on` | Trim automatically at intervals of 6 hours. |
| `cachecap schedule off` | Stop the automatic trim. |

## Keys

| Key | Function |
|---|---|
| `tab` | Go to the next tab. |
| `↑` `↓` | Select a language or a group. |
| `←` `→` | Change the limit. You can also type a size, or move the bar with the mouse. |
| `x` | Remove the limit. |
| `a` | Calculate limits from your projects. |
| `enter` | Show the packages in the language. |
| `w` | Show the next 8 weeks. |
| `s` | Save the limits. |
| `t` | Trim, or clear the selected items. |
| `b` | Trim automatically at intervals of 6 hours. |
| `r` | Measure the caches again. |
| `?` | Show all the keys. |
| `q` | Stop cachecap. |

## How cachecap selects the files to delete

cachecap gives a score to each package. It deletes the packages with the lowest scores first.

- cachecap looks for projects in your home folder. It reads lockfiles, build files, and Python virtual environments.
- Each project that uses a package increases the score of that package.
- The last date in the cache also increases the score.
- The effect of each project and each date decreases by half in 30 days.
- Worktrees of the same repository are one project.

For example, five of your projects use package A. You downloaded package A last year. You downloaded package B last week, for one test. cachecap keeps package A, and deletes package B first.

| Language | Caches | Source of the last date |
|---|---|---|
| node | npm, npx, Bun | Lockfiles, download date |
| python | pip, uv | Lockfiles, virtual environments, download date |
| go | Modules, build cache | `go.sum`, dates in the build cache |
| rust | Crates, Git dependencies | `Cargo.lock`, database of Cargo |
| java | Gradle libraries, Gradle build cache | Build files, download date |
| swift | Xcode builds, CocoaPods, Swift packages | Dates from Xcode, `Podfile.lock` |
| homebrew | Downloads | Download date |

The **builds** tab also includes these folders in your projects: `target`, `build`, `.gradle`, `.build`, `.next`, `.nuxt`, `.svelte-kit`, `.turbo`, `.parcel-cache`, and `.angular`. cachecap includes a folder only if all these conditions are correct:

- The folder is adjacent to the file of its build tool, for example `Cargo.toml`.
- Git ignores the folder, and no file in it is in a commit.
- No program from the folder operates, and its build tool does not operate in that project.

> [!CAUTION]
> Copy your APK files to a different folder before you trim the java builds. The `build` folder of Gradle contains these files, and a trim can delete them.

## Files that a trim does not delete

- Files from the last 24 hours. To change this time, set `keep_recent`.
- Items that a build tool does not download again automatically, for example Rust toolchains and Playwright browsers.
- All other files in your projects, for example `node_modules`, virtual environments, `Pods`, and `dist`.
- The cache of a tool that operates at that time. To stop the Gradle daemon, enter `gradle --stop`.

After a trim, a project that you did not use for a long time downloads its packages again. For this, you must have an internet connection.

## Settings

The settings are in the file `~/.config/cachecap/config.toml`:

```toml
keep_recent = "24h"
projects = ["~"]        # the folders where cachecap looks for projects

[downloads]
total = "15GB"          # all the languages together
node = "2GB"

[builds]
go = "10GB"
rust = "5GB"
```

1 GB is 1000³ bytes. For 1024³ bytes, write `GiB`.

| Variable | Effect |
|---|---|
| `NO_COLOR=1` | cachecap does not show colors. |
| `NO_MOTION=1` | cachecap does not show animations. |

## Known limits

- You cannot set limits for the caches of pnpm, Yarn, and Maven.
- cachecap looks for commits on a server in the data from your last `git fetch` or `git push`.
- For the **clean up** tab, cachecap reads approximately one million files in 5 seconds.
- Bun and pnpm can use the same files in `node_modules` and in their caches. Thus, you can get less free space than the list shows.
- The automatic trim does not look in the folders Desktop, Documents, and Downloads.
- Gradle build files contain only the names of some libraries. cachecap uses the download date for the other libraries.
- If uv has the setting `link-mode = "symlink"`, cachecap measures its cache but does not trim it.

## Do the tests

1. Get the code:

   ```sh
   git clone https://github.com/xatuke/cachecap.git
   cd cachecap
   ```

2. Do the tests of the rules and the screens:

   ```sh
   go test ./...
   ```

3. Do the tests with the package managers. These tests use temporary home folders and an internet connection:

   ```sh
   sh e2e/run.sh
   ```

## License

[MIT](LICENSE)
