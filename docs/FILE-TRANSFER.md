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

1. Sender: `transfer.offer {target:"receiver@host", source:"report.csv"}`.
2. Receiver: after verifying the offer and obtaining authorization,
   `transfer.accept {id:"<offer id>", destination:"incoming/report.csv"}`.
   Create the parent directory first. The receiving endpoint chooses its own
   path and must not use an unchecked filename from the offer.
3. Either endpoint can call `transfer.status {id:"<offer id>"}` or
   `transfer.cancel {id:"<offer id>"}`. Confirm completion before relying on
   the file; an accepted transfer is still in progress.

For pull, the receiver uses
`transfer.request {target:"sender@host", what:"the report", destination:"incoming/report.csv"}`;
the sender accepts with `transfer.accept {id:"<request id>", source:"report.csv"}`.
