PACKAGES = {
    "13": ["fwupd", "power-profiles-daemon", "fprintd"],
    "16": ["fwupd", "power-profiles-daemon", "fprintd", "nvtop"],
}

def ask_model():
    details = sh("hostnamectl")
    return input("Which Framework model is this?", pick_from = details, expect = "/13|16/")

def install_packages(model):
    """Installs what is missing, one package at a time, so an interrupted run
    picks up after the last package that made it."""
    missing = [p for p in PACKAGES[model] if not shell.query('dpkg -s "$package"', vars = {"package": p}).ok]
    if not missing:
        note("Every package for the Framework %s is already installed." % model)
    for package in missing:
        sh('sudo apt-get install -y "$package"', vars = {"package": package}, capture = False)

def current_boot():
    return shell.query("cat /proc/sys/kernel/random/boot_id").stdout.strip()

def reboot_once():
    before = phase("boot before reboot", current_boot)
    if current_boot() != before:
        note("The laptop has restarted.")
        return
    note("Restart now. Afterwards, open trod and resume this run.")
    sh("systemctl reboot", capture = False)

def enroll_fingerprint():
    if shell.query("fprintd-list \"$USER\"").stdout.find("finger") >= 0:
        note("A fingerprint is already enrolled.")
        return
    terminal("fprintd-enroll")
