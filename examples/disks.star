def disk_facts(disk):
    """Returns lsblk's facts about a disk, such as RM, TRAN, SIZE and MODEL, as a dictionary."""
    found = shell.query('lsblk -dnP -o RM,TRAN,SIZE,MODEL "/dev/$disk"', vars = {"disk": disk})
    if not found.ok:
        fail("there is no disk /dev/" + disk)
    facts = {}
    for pair in found.stdout.strip().split('" '):
        key, _, value = pair.partition('="')
        facts[key] = value.rstrip('"')
    return facts

def mounted_partitions(disk):
    """Returns the partitions of a disk that are mounted, as a dictionary from partition to mount point."""
    listing = shell.query('lsblk -nlo NAME,MOUNTPOINT "/dev/$disk"', vars = {"disk": disk}).stdout
    mounted = {}
    for line in listing.splitlines():
        fields = line.split(None, 1)
        if len(fields) == 2:
            mounted[fields[0]] = fields[1]
    return mounted

def check_removable(disk):
    """Stops the recipe unless disk is a removable disk that holds nothing this computer runs from."""
    facts = disk_facts(disk)
    removable = facts.get("RM") == "1" or facts.get("TRAN") == "usb" or disk.startswith("mmcblk")
    if not removable:
        fail("/dev/%s is not removable: it is %s %s, built into this computer" % (disk, facts.get("SIZE"), facts.get("MODEL")))
    for partition, mount in mounted_partitions(disk).items():
        if mount in ["/", "/boot", "/boot/efi", "/home", "[SWAP]"]:
            fail("this computer runs from /dev/%s, mounted on %s" % (partition, mount))
    note("About to erase /dev/%s: %s %s." % (disk, facts.get("SIZE"), facts.get("MODEL")))

def unmount_partitions(disk):
    """Prints how to unmount every mounted partition of a disk, so it can be written.

    Replace the echo with the command it prints to unmount them for real.
    """
    for partition in mounted_partitions(disk):
        sh('echo "Would run: sudo umount /dev/$partition"', vars = {"partition": partition})
