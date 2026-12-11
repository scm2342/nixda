# The dead-man check (plans/02 §6, plans/08 §4): the worker stays up with the heartbeats of the coordinator, and shuts
# down after the daemon stops.
{ pkgs, self }:
let
  t = import ./lib.nix { inherit pkgs self; };
in
{
  name = "nixda-dead-man";
  nodes = {
    coordinator = t.coordinator {
      workers = [ "worker1" ];
      pool.minWorkers = 1;
    };
    worker1 = {
      imports = [ (t.worker "worker1") ];
      services.nixda-worker.deadMan = {
        enable = true;
        heartbeatMaxAge = "20s";
      };
    };
  };
  testScript = ''
    import time
    start_all()
    coordinator.wait_for_unit("nixda.service")
    worker1.wait_for_unit("nixda-worker.service")

    with subtest("minWorkers: the worker is ready without builds"):
        coordinator.wait_until_succeeds("nixda status --json | grep -q '\"state\": \"ready\"'", timeout=60)

    with subtest("the heartbeats keep the worker up"):
        time.sleep(40)
        worker1.succeed("true")
        print(worker1.succeed("ls -l --time-style=full-iso /var/lib/nixda-worker/"))

    with subtest("without the daemon, the worker shuts down"):
        coordinator.succeed("systemctl stop nixda")
        worker1.wait_for_shutdown()
  '';
}
