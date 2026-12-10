package backup

// Move complete top-level entries within the mounted filesystem. Never erase
// live files to make space. A hard interruption leaves an exclusive workspace
// that blocks retries until the operator inspects both sets of files.
const volumeSwap = `
set -eu
umask 077
cd "$1"
work=.fleetdeck-restore
mkdir "$work" || { echo "Inspect existing .fleetdeck-restore before retrying" >&2; exit 1; }
mkdir "$work/new" "$work/previous"
phase=extract
move_entries() {
  src=$1
  dst=$2
  for entry in "$src"/* "$src"/.[!.]* "$src"/..?*; do
    [ -e "$entry" ] || [ -L "$entry" ] || continue
    [ "$entry" != "./$work" ] || continue
    name=${entry##*/}
    if [ -e "$dst/$name" ] || [ -L "$dst/$name" ]; then return 1; fi
    mv "$entry" "$dst/$name" || return 1
  done
}
recover() {
  trap - EXIT
  if [ "$phase" = activate ]; then move_entries . "$work/new" || exit 1; fi
  if [ "$phase" != extract ]; then move_entries "$work/previous" . || exit 1; fi
  rm -rf "$work/new"
  rmdir "$work/previous" "$work"
  exit 1
}
trap recover EXIT
tar xzf "$2" -C "$work/new"
[ ! -e "$work/new/$work" ] && [ ! -L "$work/new/$work" ] || exit 1
phase=save
move_entries . "$work/previous"
phase=activate
move_entries "$work/new" .
trap - EXIT
rm -rf "$work"
`
