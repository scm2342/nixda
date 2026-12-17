# The logo (docs/logo): build.py writes the SVG files (the text as paths, from Inter Bold, so that the SVG does not
# depend on the fonts of the viewer); rsvg-convert makes the PNG files. docs/logo/build.sh builds it and copies the
# files. Not in `check`.
{
  runCommand,
  python3,
  librsvg,
  inter,
}:
runCommand "nixda-logo"
  {
    nativeBuildInputs = [
      (python3.withPackages (p: [ p.fonttools ]))
      librsvg
    ];
  }
  ''
    mkdir -p $out
    python3 ${../docs/logo/build.py} ${inter} $out
    for s in 16 32 48 64 128 256 512; do
      rsvg-convert -w $s -h $s -o $out/nixda-icon-$s.png $out/nixda-icon.svg
    done
    rsvg-convert -w 1200 -o $out/nixda-logo.png $out/nixda-logo.svg
    rsvg-convert -w 1200 -o $out/nixda-logo-dark.png $out/nixda-logo-dark.svg
  ''
