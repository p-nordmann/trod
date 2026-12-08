def add_to_site_report(site, kind, address):
    """Adds a device, its address and MAC address to the site's report in ~/site-reports."""
    neighbour = shell.query('ip neigh show "$address"', vars = {"address": address}).stdout.split()
    mac = neighbour[neighbour.index("lladdr") + 1] if "lladdr" in neighbour else "unknown"
    when = shell.query("date '+%Y-%m-%d %H:%M'").stdout.strip()
    folder = shell.get("HOME") + "/site-reports"
    sh(
        'mkdir -p "$folder" && printf "%s\\t%s\\t%s\\t%s\\n" "$when" "$kind" "$address" "$mac" >> "$folder/$site.tsv"',
        vars = {"folder": folder, "when": when, "kind": kind, "address": address, "mac": mac, "site": site},
    )
