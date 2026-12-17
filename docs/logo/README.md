# The logo

<img src="nixda-logo.svg" alt="nixda!" width="360">

- The ring is the empty set: "nix da" is German for "nothing there". With no builds, nixda runs no machines.
- The orange lambda (Nix) breaks through the ring. Its long leg is the slash of the empty set.
- The word mark is "nixda!": in German, "nixda!" also means "nope!".

| File | Use |
|------|-----|
| `nixda-logo.svg`, `nixda-logo.png` | the logo on a light background (transparent) |
| `nixda-logo-dark.svg`, `nixda-logo-dark.png` | the logo on a dark background |
| `nixda-icon.svg`, `nixda-icon-<size>.png` | the icon alone (16 to 512 px), for example a favicon or an avatar |

Colours: blue `#3f6fb5`, orange `#f08c2e`, ink `#1d2b3a`. The font of the word mark is Inter Bold; the SVG files have
the text as paths, so they do not need the font.

## Change the logo

1. Edit `build.py`. Do not edit the SVG or PNG files by hand: the next build overwrites them.
2. Run `build.sh`. It needs only Nix: it builds `legacyPackages.<system>.logo` (fontTools, Inter, rsvg-convert) and
   copies the files here.
3. Commit `build.py` and the files together.
