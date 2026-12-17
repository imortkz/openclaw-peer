# File transfer through the OpenClaw peer

Before: the OpenClaw tool could send text or run a lane; it could not exchange a file.
After: the tool binds a local file to a negotiated Sessionbus transfer. Both
endpoints make an explicit decision; a notice never accepts a transfer itself.

```mermaid
flowchart LR
  A[OpenClaw sessionbus tool] --> B{Bound identity}
  B -->|ordinary agent| JS[Gateway JS SDK peer]
  B -->|lane session| GO[Unix bridge → Go SDK Worker]
  JS --> S[Sessionbus 0.5.16]
  GO --> S
  S <-->|negotiation and file chunks| P[Other transfer-capable peer]
  JS --> JF[Agent workspace]
  GO --> GF[Admitted lane cwd]
```

The SDK owns transfer negotiation, the byte stream, cancellation, quotas and
publication. The plugin supplies the local workspace policy. The daemon never
receives endpoint paths in transfer RPCs. Workspace paths are local to the
endpoint and relative paths are resolved there, not relative to the gateway's
process directory. Both sides must negotiate support. Older daemons can still
carry ordinary Sessionbus calls; they cannot exchange files.

This is a workspace path policy, not an OS sandbox. Do not give untrusted local
processes write access to the workspace or its parent directories. The process
still has its normal OS privileges, and the JavaScript SDK uses path-based
publication. Existing destination files are never replaced by the OpenClaw
endpoint. Public data such as an offer's display name or a request's description
goes to the other peer; do not put secrets in those fields.

## Example

1. Sender: `transfer.offer {target:"receiver@host", source:"report.csv", name:"attachment.csv"}`.
2. Receiver: after verifying the offer and obtaining authorization,
   `transfer.accept {id:"<offer id>", destination:"incoming/report.csv"}`.
   Create the parent directory first. The receiving endpoint chooses its own
   path and must not use an unchecked filename from the offer.
3. Either endpoint can call `transfer.status {id:"<offer id>"}` or
   `transfer.cancel {id:"<offer id>"}`. Confirm completion before relying on
   the file; an accepted transfer is still in progress.

For pull, the receiver uses
`transfer.request {target:"sender@host", what:"the report", destination:"incoming/report.csv"}`;
the sender accepts with `transfer.accept {id:"<request id>", source:"report.csv", name:"attachment.csv"}`.

## Authority and workspace changes

The ordinary peer pins its configured directory at startup and checks it before
offer, request, accept, prepare and publication. After a detected change or
unavailable directory restart the peer, even if the old path is restored.
Status and cancellation remain available. A lane checks the directory identity
captured at attach before opening and publishing. These checks do not protect
against a hostile local process racing filesystem operations.

Only enable the tool for trusted agents, including dynamic channel routes.
Lane permission modes (including plan) govern ACP permission requests, not
Sessionbus file operations. A trusted caller may create a new file even in
plan mode. The plugin does not obtain separate human approval per file.
An offer without an explicit name discloses the source basename before
acceptance. Use a neutral name, e.g. `name:"attachment.bin"`, if sensitive.

## Maintainers

The vendored Go SDK 0.5.16 has local changes in transfers.go for cancellation
before worker startup and cleanup on failed creation. Preserve these and
transfer_lifecycle_test.go when refreshing vendor until fixed upstream.

Run the SDK regressions explicitly from lane/ (Go skips vendor in ./...):

    go test -mod=vendor -race -count=100 github.com/antst/sessionbus/bus/sdk/go
