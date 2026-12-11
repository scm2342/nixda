# The builds of the level C tests (plans/09 §3): a NixOS VM test with two nodes (needs kvm on the worker).
# quick: about one minute on a worker. long: the same nodes and a sleep, so that FIS can interrupt the worker during
# the build. Both are not in a public cache: the worker must build them.
{ pkgs, sleep }:
pkgs.testers.runNixOSTest {
  name = "nixda-e2e-${if sleep == 0 then "quick" else "long"}";
  nodes.server = {
    services.nginx.enable = true;
    networking.firewall.allowedTCPPorts = [ 80 ];
  };
  nodes.client =
    { pkgs, ... }:
    {
      environment.systemPackages = [ pkgs.curl ];
    };
  testScript = ''
    start_all()
    server.wait_for_unit("nginx.service")
    server.wait_for_open_port(80)
    client.wait_until_succeeds("curl -sf http://server/")
  ''
  + pkgs.lib.optionalString (sleep > 0) ''
    client.succeed("sleep ${toString sleep}")
  '';
}
