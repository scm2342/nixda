# Spike S-1: a small NixOS VM test with two nodes. The nonce makes the derivation new, so that Nix runs the test
# and does not substitute the result. The same file runs on the EC2 instance (user-data.sh) and on a local KVM host.
# nix build -L --impure --expr 'import ./test.nix { nonce = "1"; }'
{ nonce }:
let
  # nixos-26.05, the same revision as flake.lock of nixda
  pkgs = import (fetchTarball {
    url = "https://github.com/NixOS/nixpkgs/archive/94c3211b0ee8ba969a3f12eb4aff8ba0f72971dd.tar.gz";
    sha256 = "sha256-IEuDsf80ubivfpidbRsIm30HVo7PZIdZt1stRsbaY4Y=";
  }) { };
in
pkgs.testers.runNixOSTest {
  name = "s1-${nonce}";
  nodes.a = { };
  nodes.b = { };
  testScript = ''
    start_all()
    a.wait_for_unit("multi-user.target")
    b.wait_for_unit("multi-user.target")
    a.succeed("ping -c 1 b")
    print("kvm in the guest:", a.succeed("ls -l /dev/kvm 2>&1 || true").strip())
  '';
}
