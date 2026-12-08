def release_url():
    """Returns where the files of the latest release are downloaded from.

    Set TROD_RELEASES to download them from somewhere else.
    """
    return shell.get("TROD_RELEASES") or "https://github.com/p-nordmann/trod/releases/latest/download"

def recipe_folder():
    """Returns the first folder in TROD_PATH, or the folder trod install puts recipes in."""
    path = shell.get("TROD_PATH")
    if path:
        return path.split(":")[0]
    return (shell.get("XDG_CONFIG_HOME") or shell.get("HOME") + "/.config") + "/trod/recipes"

def mounted_drives():
    """Lists the drives mounted under /media, /run/media or /Volumes, one quoted folder per line."""
    return shell.query("""sh -c 'for dir in /media/"$USER"/* /run/media/"$USER"/* /Volumes/*; do
        [ -d "$dir" ] && [ "$dir" != "/Volumes/Macintosh HD" ] && printf "\\"%s\\"\\n" "$dir"
    done; true'""").stdout

def recipe_files(folder):
    """Lists the recipe and Starlark files in folder."""
    return shell.query("ls \"$folder\" | grep -E '[.](recipe|star)$'", vars = {"folder": folder}).stdout

def recipe_name(title):
    """Turns a title such as "Connect to the VPN" into a recipe name such as connect_to_the_vpn."""
    name = ""
    for c in title.lower().elems():
        if c in "abcdefghijklmnopqrstuvwxyz0123456789":
            name += c
        elif not name.endswith("_"):
            name += "_"
    name = name.strip("_")
    if not name or name[0].isdigit():
        name = "recipe_" + name
    return name

def new_recipe_text(title):
    """Returns a short recipe to start from."""
    return "\n".join([
        "",
        '@recipe %s "%s"' % (recipe_name(title), title.replace('"', "'")),
        "@about One line on what this recipe is for.",
        "",
        "# A comment on its own line is shown with the next step.",
        "",
        "ls",
        '@ask file "Which file?"',
        "",
        'echo "You picked $file"',
        "",
    ])

def edit_until_valid(file):
    """Opens file in the editor, then checks the recipes, until they are clean or the operator stops."""
    editor = shell.get("VISUAL") or shell.get("EDITOR") or "nano"
    for _ in range(100):
        terminal(editor + ' "$file"', vars = {"file": file})
        problems = sh("trod check 2>&1 >/dev/null", check = False)
        if problems.ok:
            return
        for problem in problems.stdout.strip().splitlines():
            note(problem)
        if input("Open the file again to fix it?", pick_from = "yes no", expect = "word") != "yes":
            return

def recipes_on_drives():
    """Lists the folders on mounted drives that hold recipes, one quoted folder per line."""
    return shell.query("""sh -c 'for dir in /media/"$USER" /run/media/"$USER" /Volumes; do
        [ -d "$dir" ] && find "$dir" -maxdepth 4 -name "*.recipe" 2>/dev/null
    done | sed "s|/[^/]*\\$||" | sort -u | sed "s/.*/\\"&\\"/"'""").stdout

def find_recipes(source):
    """Returns the folder holding the recipes in source, a folder or a git repository.

    A repository is cloned first. When source holds several recipe folders, the operator picks one.
    """
    if source.startswith("~/"):
        source = shell.get("HOME") + source[1:]
    top = source
    if "://" in source or source.startswith("git@"):
        top = (shell.get("XDG_CACHE_HOME") or shell.get("HOME") + "/.cache") + "/trod/import"
        sh('rm -rf "$top" && git clone --depth 1 "$source" "$top"', vars = {"top": top, "source": source}, capture = False)
    folders = shell.query("""sh -c 'find "$1" -maxdepth 3 -name .git -prune -o -name "*.recipe" -print |
        sed "s|/[^/]*\\$||" | sort -u | sed "s/.*/\\"&\\"/"' sh "$top" """, vars = {"top": top}).stdout.strip()
    if not folders:
        fail("there are no .recipe files in " + source)
    if len(folders.splitlines()) == 1:
        return folders.strip('"')
    return input("Which folder?", pick_from = folders, expect = "path")

def import_recipes(source, folder):
    """Copies the .recipe and .star files in source to folder, asking before replacing changed ones."""
    changed = shell.query("""sh -c 'cd "$1" && for f in *.recipe *.star; do
        [ -f "$f" ] && [ -f "$2/$f" ] && ! cmp -s "$f" "$2/$f" && echo "$f"
    done; true' sh "$source" "$folder" """, vars = {"source": source, "folder": folder}).stdout.split()
    replace = "no"
    if changed:
        note("Yours differ from the ones you import: " + ", ".join(changed))
        replace = input("Replace yours?", pick_from = "yes no", expect = "word")
    sh("""sh -c 'mkdir -p "$2" && for f in "$1"/*.recipe "$1"/*.star; do
        [ -f "$f" ] || continue
        if [ "$3" = yes ] || [ ! -e "$2/${f##*/}" ]; then cp "$f" "$2/" && echo "Imported ${f##*/}"; fi
    done' sh "$source" "$folder" "$replace" """, vars = {"source": source, "folder": folder, "replace": replace}, capture = False)

def config_file():
    """Returns the file that holds trod's settings."""
    return (shell.get("XDG_CONFIG_HOME") or shell.get("HOME") + "/.config") + "/trod/config.toml"

def config_text():
    """Returns a settings file that lists every setting with its default value."""
    return "\n".join([
        "# trod settings.",
        "",
        "# Clicking and dragging in the tray. Set it to false to select text with",
        "# the mouse as usual.",
        "mouse = true",
        "",
        "# More folders to read recipes from, besides ~/.config/trod/recipes,",
        '# such as ["~/work/runbooks"].',
        "recipe_folders = []",
        "",
        "# Git repositories of recipes. The Update recipe sources recipe downloads",
        "# them, and again whenever you want the latest version. Add one",
        "# [[sources]] table for each, like this one:",
        "#",
        "# [[sources]]",
        '# name = "team"',
        '# url = "https://github.com/acme/runbooks"',
        '# branch = "main"',
        "",
        "# Jev, from TypeSafe, suggests the answer to a question by reading the",
        "# command's output; you still confirm it. The question and the output are",
        "# sent to TypeSafe. Get a key at https://console.typesafe.ai/keys.",
        "[jev]",
        "enabled = false",
        'api_key = ""',
        'model = "jev-latest"',
        "# Recipes whose questions take Jev's answer by themselves when Jev is sure",
        '# of it, such as ["connect_to_the_vpn"]. Every step still waits for enter.',
        "autopilot = []",
        "",
    ])

def start_config_file():
    """Writes a settings file that lists every setting, unless there is one, and returns it."""
    file = config_file()
    if not shell.query('test -e "$file"', vars = {"file": file}).ok:
        # The step looks again: a check stopped with ctrl-c also says there is no file.
        sh("""sh -c '[ -e "$1" ] || { mkdir -p "$(dirname "$1")" && printf "%s" "$2" > "$1" && chmod 600 "$1"; }' sh "$file" "$text" """,
           vars = {"file": file, "text": config_text()})
    return file

def update_sources():
    """Downloads each recipe source in the settings, replacing the copy downloaded before."""
    sources = recipe_sources()
    if not sources:
        fail("there are no sources in " + config_file() + ". The Configure trod recipe adds them.")
    for source in sources:
        sh('mkdir -p "$folder" && git -C "$folder" init -q && git -C "$folder" fetch --depth 1 "$url" "$ref" && git -C "$folder" reset -q --hard FETCH_HEAD',
           vars = {"folder": source.folder, "url": source.url, "ref": source.branch or "HEAD"}, capture = False)
