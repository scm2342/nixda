# The presentation (docs/presentation, AGENTS.md): build.py makes the pptx with python-pptx, LibreOffice converts it to
# docs/nixda.odp and docs/nixda.pdf. In the Nix sandbox (not with nix-shell: an agent session can not run
# nix-shell, its sandbox does not permit Nix to read /). The fonts of build.py (Liberation Sans and Mono) are in the
# build, so that the PDF does not depend on the fonts of the host. Not in `check` (legacyPackages: LibreOffice is
# large); docs/presentation/build.sh builds it and copies the files.
{
  runCommand,
  python3,
  libreoffice,
  liberation_ttf,
  makeFontsConf,
  poppler-utils,
  imagemagick,
}:
runCommand "nixda-presentation"
  {
    nativeBuildInputs = [
      (python3.withPackages (p: [ p.python-pptx ]))
      libreoffice
      poppler-utils
      imagemagick
    ];
    FONTCONFIG_FILE = makeFontsConf { fontDirectories = [ liberation_ttf ]; };
  }
  ''
    export HOME=$TMPDIR
    mkdir -p $out
    python3 ${../docs/presentation/build.py} nixda.pptx
    lo=(soffice "-env:UserInstallation=file://$TMPDIR/lo-profile" --headless)
    "''${lo[@]}" --convert-to odp --outdir $out nixda.pptx
    "''${lo[@]}" --convert-to pdf --outdir $out $out/nixda.odp
    test -s $out/nixda.odp && test -s $out/nixda.pdf
    # The pages as small images, for the check of the layout (text that does not fit); build.sh does not copy them.
    mkdir -p $out/pages
    pdftoppm -r 60 -png $out/nixda.pdf $out/pages/slide
    # Contact sheets of four pages each, for a fast check of all pages.
    mkdir -p $out/sheets
    montage $out/pages/slide-*.png -tile 2x2 -geometry +6+6 -background '#888888' $out/sheets/sheet-%02d.png
  ''
