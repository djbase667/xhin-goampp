#!/usr/bin/env sh
set -eu

if [ -z "${HOME:-}" ]; then
  printf 'HOME is not set; refusing to remove user files.\n' >&2
  exit 1
fi

rm -f "$HOME/.local/bin/xhingoampp"
rm -f "$HOME/.local/share/applications/xhingoampp.desktop"
rm -f "$HOME/.local/share/icons/hicolor/512x512/apps/xhingoampp.png"
printf 'Xhin GoAmpp application files removed from your home directory.\n'
printf 'Project files in ~/XhinGoAmpp/www were not changed.\n'
