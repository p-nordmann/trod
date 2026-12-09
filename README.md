# trod

Runbooks that run in your own shell. A *trod* is a footpath worn by the people who walked it
before you.

Press **ctrl-g** at the prompt. A tray opens over the top of your terminal. Pick a recipe.
trod shows each command, then runs it in your shell when you press enter, so `cd` and
`export` stick. When the value you need is in a command's output, you point at it instead of
copying and pasting. Close the tray and your terminal is exactly as it was. Leave at any
question and come back later, even from another terminal.

## Install

```bash
curl -fsSL https://trod.sh/install | sh
```

This downloads the latest [release](https://github.com/p-nordmann/trod/releases) for Linux
(x86-64 or ARM) or a Mac with an Apple chip. It installs trod to `~/.local/bin` and its
recipes to `~/.config/trod/recipes`, and sets up your shell. Then open a new terminal and
press ctrl-g. Running it again, or the **Upgrade trod** recipe, upgrades trod and the recipes
you have not edited. A recipe you edited is kept, with the new version next to it in a `.new`
file.

- `sh trod.sh` installs from the folder it is in instead: a copy of this repository, which
  needs Go 1.26 or newer, or the release files on a USB key.
- `curl -fsSL https://trod.sh/install | sh -s zsh fish` sets up the shells you name. With no
  name, it is the shells set up before, or else the one in `$SHELL`.
- bash needs version 4 or newer. On a Mac, use zsh or a newer bash from Homebrew.

trod comes with recipes for itself: **Upgrade trod**, **Put trod on a USB key** (to install
it on other computers, Linux or Mac), **Write a new recipe**, **Edit a recipe**, **Import
recipes**, **Configure trod** and **Update recipe sources**.

Example recipes, for ideas and demos, are in [`examples`](examples/README.md).

## Writing a recipe

Recipes live in `~/.config/trod/recipes`. There are two kinds of file:

- **`.recipe` files are shell.** You write commands as you would type them, plus a few `@`
  lines for questions and notes. Most recipes need nothing else. The file name is the topic,
  and a file can hold several recipes.
- **`.star` files are [Starlark](https://github.com/bazelbuild/starlark)**, a small Python,
  for logic that shell makes awkward: deciding what to do from a command's output, retrying,
  reusing steps across recipes.

`trod check` lists every recipe and shows mistakes with their line numbers.

### In a `.recipe` file

```text
@recipe open_container "Open a shell in a container"
@about Pick a running container, look at its last logs and open a shell in it.

# Containers that stopped are not listed.

docker ps
@ask container "Which container?" expect=word

docker logs --tail 20 "$container"

@call note("Type exit to leave " + container + ".")
@terminal docker exec -it "$container" sh
```

- **Commands** run in your own shell. A blank line ends a step, except inside quotes,
  parentheses or a here-document.
- **`# comments`** on their own line are shown with the next step.
- **`@ask name "Question"`** shows the output of the step above it. You pick a value with the
  arrow keys or the mouse, or type one. `expect=` says what to look for, see
  [answer formats](#answer-formats).
- **`$name`** in a later command is the answer.
- **`@terminal command`** hands the terminal to an interactive program, such as `ssh`.
- **`@shell bash zsh`** under `@recipe` limits a recipe to some shells.
- **`@jev off`** keeps the outputs of the questions that follow from [Jev](#jev), until
  `@jev on`.

These lines take Starlark after the directive: `@let name = expression`,
`@call function(...)`, `@if` / `@elif` / `@else` / `@end`, `@for name in list` / `@end`, and
`@return`.

### In a `.star` file

A `.star` file holds functions. This one backs up a folder, and warns first when an old
backup is about to be replaced:

```python
def back_up(folder):
    archive = folder + ".tar.gz"

    old = shell.query('test -e "$archive"', vars = {"archive": archive})
    if old.ok:
        note("This replaces the backup made before.")

    sh('tar czf "$archive" "$folder"', vars = {"archive": archive, "folder": folder})

    return archive
```

A recipe calls it with `@let archive = back_up("/home/me/notes")`.

- **`shell.query`** looks at the system quietly. **`sh`** is a step, like a command line in a
  `.recipe` file.
- **`vars`** fills `$archive` and `$folder` in the command. Never paste values into the
  command text: it breaks on spaces and quotes.

## Using it

| Where | Keys |
|---|---|
| Recipe list | type to search · ↑↓ choose · enter open · ctrl-x twice to stop a run · esc close |
| Next step | enter run · ctrl-s skip · ctrl-b previous step · esc back to the shell · ctrl-x twice to stop the run |
| Question | ←→↑↓ pick a value · shift+→ widen it · type or paste · enter accept · ctrl-r run the command again |
| Failed step | enter run again · ctrl-s carry on anyway |
| Mouse | click to choose · double-click to accept · drag over output to pick that text |

- The tray shows the main keys for that moment.
- **ctrl-x** twice stops the run from any step or question.
- **ctrl-c** stops the whole step, not just the command that was running. A program that
  catches ctrl-c and ends normally, such as `ping`, lets the step go on.
- **ctrl-b** goes back a step, to undo a skip or change an answer, also after a recipe stopped
  on an error. Nothing runs again on the way back. What steps already did in your shell stays
  done.
- To come back to a run, press ctrl-g in any terminal and pick the run marked ↻.
- Runs are lost when you log out or reboot, unless the recipe uses [phases](#phases).

## Reference

### Answer formats

| `expect=` | Picks |
|---|---|
| `word` | anything between spaces (the default) |
| `number` | `1500`, `-3`, `0.75` |
| `ipv4` | `10.42.0.17` |
| `mac` | `2c:cf:67:0a:11:3b` |
| `url` | `https://example.com/a`, `ssh://root@host` |
| `path` | `/var/log/syslog`, `~/notes`, `"/tmp/My Files/a.txt"` without the quotes |
| `quoted` | the text between `"…"` or `'…'` |
| `text` | a whole line |
| `/regex/` | text matching the regular expression |

### Functions

| Function | What it does |
|---|---|
| `sh(command, vars={}, check=True, capture=True)` | A step. Returns `.stdout`, `.status`, `.ok`. |
| `input(question, pick_from=None, expect=None)` | A question, like `@ask`, optionally about the result of `sh()`. |
| `terminal(command, vars={})` | Run an interactive program. Returns its exit status. |
| `shell.query(command, vars={})` | A quiet check: nothing shows, and nothing it changes stays. Returns `.stdout`, `.stderr`, `.status`, `.ok`. In fish it sees only exported variables. |
| `shell.get(name)` | Read a shell variable. `None` when unset. |
| `phase(name, function)` | Run `function` once and save its result to disk. |
| `note(text)` | Show a message with the next step. |
| `jev(on)` | Like `@jev on` and `@jev off`. |
| `recipe_sources()` | The sources in the settings, with `.name`, `.url`, `.branch`, `.folder`. |

Every function and recipe can call every other one. Steps run inside a shell function:
`declare` and `typeset` need `-g` to stick, and in fish, `set -g`.

### Phases

```python
model = phase("model", ask_model)
phase("packages", lambda: install_packages(model))
```

A finished phase is saved with its return value, so the run survives a reboot. Resuming
starts the recipe again from the top: finished phases return their saved value without
running. Write phases so they check what is already done.

### Settings

`~/.config/trod/config.toml`. Every setting is optional. **Configure trod** writes the file
with each one explained, and `trod check` reports mistakes in it.

```toml
mouse = true                             # false lets the terminal select text as usual
recipe_folders = ["~/work/runbooks"]     # more folders of recipes

[[sources]]                              # a git repository of recipes, one per [[sources]]
name = "team"
url = "https://github.com/acme/runbooks"
branch = "main"                          # optional

[jev]
enabled = true
api_key = "..."                          # from https://console.typesafe.ai/keys
model = "jev-latest"
autopilot = ["open_container"]           # recipes that take Jev's sure answers by themselves
```

### Jev

Jev, a model from [TypeSafe](https://typesafe.ai), reads a question and the output it points
at, and puts the cursor on the value that most likely answers it. A line above the answer says
how sure it is. You confirm with enter, unless autopilot is on, and the tray never waits for
Jev. The question and that output are sent to TypeSafe, so Jev is off unless you turn it on,
and recipes keep secret outputs from it with `@jev off`.

**Autopilot:** in the recipes named in `autopilot`, a question takes Jev's answer by itself
when Jev is sure of it, and the history marks it with ✦. Every step still waits for enter, and
a question you go back to with ctrl-b waits for you.

### Files

| What | Where |
|---|---|
| Recipes | `~/.config/trod/recipes`, plus the folders and sources in the settings. `TROD_PATH`, folders separated by `:`, replaces them all. |
| Downloaded sources | `~/.local/share/trod/sources` |
| Saved runs | `~/.local/state/trod/runs` |

## Tests

```bash
go test ./...
```

The end-to-end tests drive real shells in tmux against fake commands in `testdata/fakes`.
They need `tmux`, and run for each of bash, zsh and fish that is installed.

To measure how well Jev answers, on about a thousand made-up questions, with your key:

```bash
JEV_EVAL=1 TYPESAFE_API_KEY=... go test -run TestJevEval -v
```

## Releasing

1. Set `version` in `main.go`, such as `0.2.0`, and commit.
2. Tag the commit `v0.2.0` and push the tag.

GitHub Actions runs the tests, then publishes the release with the files `build-release.sh`
makes. `https://trod.sh/install` must lead to the latest `trod.sh`:
`https://github.com/p-nordmann/trod/releases/latest/download/trod.sh`.

## Website

The page at [trod.sh](https://trod.sh) is `site/public/index.html`, hosted on Cloudflare.
`site/public/_redirects` sends `https://trod.sh/install` to the latest `trod.sh`. To publish
the page, with Node installed:

```bash
cd site && npx wrangler deploy
```

## License

MIT, see [LICENSE](LICENSE).
