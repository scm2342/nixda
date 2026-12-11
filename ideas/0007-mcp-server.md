# IDEA-0007: An MCP server for debugging and development

- Status: Promoted to roadmap Phase 2 (05), 2026-12-11
- Date: 2026-12-11
- Related ADRs: ADR-0002 (security first: the server must not give more access than the CLI), ADR-0004 (Go, one
  binary: the server is a command of `nixda`)

## Idea

`nixda mcp` is a Model Context Protocol server (transport `stdio`). An AI agent (for example a coding agent) starts it
on the coordinator host, or through SSH. The server connects to the Unix socket of the daemon (02 §2), as the CLI
does. It gives tools such as:

- Read: the state of the daemon (`nixda status`), the workers and their states, the queue, the waiting builds and
  the reason for each wait, the log of a build, the journal of a worker (through the SSH connection of the worker
  monitor), the metrics, the cloud resources with the tags of the coordinator, the console output of a worker.
- Change (only when the operator enables it): drain a worker, terminate a worker, cancel a build.

The first use is debugging and development: during the work on nixda, an agent can examine a coordinator in a VM
test or on AWS (for example: "why does this build wait?", "why did this worker go away?"). It does not need to put
together many commands of the CLI, of `aws` and of SSH.

## Reason

- Faster debugging: the state is in many places (the daemon, the Nix store, the workers, the cloud). One server
  collects it, with the relations (build → worker → instance).
- The spikes of Phase 0 showed that the agent uses many small commands and scripts for this (for example the serial
  console, the metadata service, the cloud inventory). The same tools help when nixda runs.
- Later possibly also for operators and users ("where is my build?").

## Notes

- Security (ADR-0002): the server has exactly the rights of the Unix socket (the file permissions decide who can
  use it). No network listener in the first version. The tools that change something are off by default.
- Build logs and journals are data from the users of nixda. An agent must treat them as untrusted data (prompt
  injection). The server marks them as such and does not put them into the tool descriptions.
- The server needs the same queries as the CLI. A good API of the daemon (02 §2) is the precondition; the server is
  then a small layer. A Go SDK for MCP exists (`github.com/modelcontextprotocol/go-sdk`).
- For the VM tests: an agent can also use the server in a test VM (`vm-test` with an interactive driver).
- The tools that read the cloud need the permissions of the coordinator (03 §6). The console output needs
  `ec2:GetConsoleOutput` (S-1 §4), which the coordinator does not have now.
