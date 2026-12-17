#!/usr/bin/env bash
# Build the logo files of docs/logo from build.py: the Nix build nix/logo.nix (fontTools, Inter and rsvg-convert in
# the Nix sandbox), then a copy into docs/logo. Nix sees only the files that git tracks.
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
root="$(git -C "$here" rev-parse --show-toplevel)"
system="$(nix eval --raw --impure --expr builtins.currentSystem 2>/dev/null || echo x86_64-linux)"
built="$(nix build --no-link --print-out-paths "$root#legacyPackages.$system.logo")"
install -m 0644 "$built"/*.svg "$built"/*.png "$here/"
echo "wrote the logo files to $here"
