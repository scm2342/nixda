# Documentation

| File | Content |
|------|---------|
| `tutorial-aws.md` | tutorial for the operator: nixda on AWS, from an empty account to the first build |
| `tutorial-home.md` | tutorial for the operator: a coordinator at home (hybrid host, IAM Roles Anywhere) |
| `using.md` | guide for the users: remote store, remote builder, cache, messages |
| `nixda.odp` | concept presentation (LibreOffice Impress) |
| `nixda.pdf` | PDF of the presentation |
| `presentation/build.py` | source of the presentation |
| `presentation/build.sh` | builds the `.odp` and the `.pdf` |
| `logo/` | the logo: `nixda-logo.svg` (also `-dark`), `nixda-icon.svg`, PNG files; `logo/README.md` |

## Change the presentation

1. Edit `presentation/build.py`. Do not edit `nixda.odp` by hand, because the next build overwrites it.
2. Run `presentation/build.sh`. This needs only Nix: it builds `legacyPackages.<system>.presentation` (python-pptx,
   LibreOffice and the fonts of the slides, in the Nix sandbox) and copies the files here. The build also has the pages
   as images (`pages/` of the store path) and contact sheets of four pages (`sheets/`), for a check of the layout.
3. Commit `build.py`, `nixda.odp` and `nixda.pdf` together.

The presentation always contains these slides: the architecture overview, the current state, security, and ease of
use (the view of the user). The text uses ASD-STE100 (ADR-0003).
