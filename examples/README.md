# Example recipes

Recipes for ideas, and for demos. trod does not install them.

| Recipe | Shows |
|---|---|
| **Write a disk image to an SD card or USB key** (`disks.recipe`) | Picking the right disk from `lsblk`, and refusing one this computer runs from. |
| **Free space on a disk that is almost full** (`oncall.recipe`) | Following `df` and `du` down to the file to delete. |
| **Deal with a crash-looping pod** (`oncall.recipe`) | Finding the cluster named in an alert, not the one `kubectl` points at. |
| **Commission a device on site** (`field.recipe`) | Finding a device by its maker in `arp-scan`, and keeping a site report. |

They are dry runs: a step that would change something, such as erasing a disk or deleting a
pod, prints the command instead of running it. **Commission a device on site** still writes
two things: its site report, in `~/site-reports`, and the line `ssh` adds to
`~/.ssh/known_hosts` for a device it has not seen. To run a step for real, replace its
`echo "Would run: ..."` with the command it prints.

To use them, add this folder to `recipe_folders` in the [settings](../README.md#settings),
or copy the files you want into `~/.config/trod/recipes`.
