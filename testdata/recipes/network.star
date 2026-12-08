def ensure_shared_connection(iface):
    """Make iface share this computer's network with whatever is plugged in.

    Reuses an active shared profile, otherwise activates a saved one, otherwise
    creates one. Returns the profile name.
    """
    vars = {"iface": iface}
    active = shell.query('nmcli -g GENERAL.CONNECTION device show "$iface"', vars = vars).stdout.strip()
    if active and profile_settings(active)[0] == "shared":
        note('Reusing "%s", which already shares this computer\'s network on %s.' % (active, iface))
        return active
    if active:
        note('%s is used by "%s". The next step replaces it with a shared connection.' % (iface, active))
    saved = shared_profile_for(iface)
    if saved:
        sh('nmcli connection up "$profile" ifname "$iface"', vars = {"profile": saved, "iface": iface}, capture = False)
        return saved
    profile = "shared-" + iface
    sh('nmcli connection add type ethernet ifname "$iface" con-name "$profile" ipv4.method shared',
       vars = {"profile": profile, "iface": iface}, capture = False)
    sh('nmcli connection up "$profile"', vars = {"profile": profile}, capture = False)
    return profile

def shared_profile_for(iface):
    """Returns a saved Ethernet profile that shares the network on iface, or None."""
    listing = shell.query("nmcli -t -f NAME,TYPE connection show").stdout
    fallback = None
    for row in listing.splitlines():
        name, _, kind = row.rpartition(":")
        if kind != "802-3-ethernet":
            continue
        name = name.replace("\\:", ":").replace("\\\\", "\\")
        method, interface = profile_settings(name)
        if method != "shared":
            continue
        if interface == iface:
            return name
        if interface == "" and fallback == None:
            fallback = name
    return fallback

def profile_settings(name):
    """Returns the IPv4 method and the interface a profile is bound to."""
    out = shell.query('nmcli -g ipv4.method,connection.interface-name connection show "$profile"', vars = {"profile": name}).stdout
    lines = out.split("\n") + ["", ""]
    return lines[0].strip(), lines[1].strip()
