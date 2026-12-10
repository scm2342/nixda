# nixda

A Nix remote builder and remote store that runs the builds on cloud VMs: started when builds come in, stopped when
they are done. The first provider is AWS EC2 (`m8i` spot instances with nested KVM, for NixOS VM tests).

**Status: concept.** No code yet. The design is in [`plans/`](plans/README.md).
