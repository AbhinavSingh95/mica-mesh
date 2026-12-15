# Security policy

## Supported versions

Mica Mesh is an MVP. Only the latest commit on `main` and the latest release candidate get fixes. There is no signed, published release yet.

## Security model

Local and LAN modes use trusted network access. Their boundaries are as follows.

- **No authentication.** The Controller and Agents do not authenticate peers. The Chat Completions API does not authenticate clients.
- **No encryption on the mesh.** gRPC traffic between the Controller and Agents is not encrypted.
- **The API listens on loopback by default.** `--http-listen` can expose it on the LAN. Do this only on a network that you trust.
- **The mesh and API listeners accept connections from the LAN.** Use `--local` to keep a role on loopback.
- **The model runtime listens only on loopback.** The Agent starts it with an explicit argument list, never through a shell.
- **The model download is pinned.** Setup downloads one model over HTTPS and checks its size and SHA-256 digest before use.

Keep the local and LAN listeners on trusted interfaces.

In remote mode the Controller authenticates API requests over HTTPS. Its Agent listener requires TLS 1.3 and a current client certificate issued by this Controller. The Mac opens the connection. The local administration RPC remains accessible to processes on the Controller host. Restrict host access to trusted operators.

The owner key controls application access. A ten-minute, single-use invitation enrols an Agent. Treat the invitation and each role’s private state as credentials. The owner can revoke an Agent by its enrolment ID. A connected Agent loses access on its next heartbeat or session expiry. Restart the Controller after replacing the owner key or server certificate. See [Remote Controller](docs/api.md#remote-controller).

## Report a vulnerability

Report vulnerabilities privately. Use **Report a vulnerability** on the repository's **Security** tab. Do not open a public issue, pull request, or discussion.

Include:

- The affected version (`mica-mesh version`) or commit.
- The steps to reproduce the problem, and its impact.
- Any proof of concept, logs, or configuration that helps. Remove secrets and personal data first.

We will acknowledge your report, agree a fix and a disclosure date with you, and credit you unless you ask us not to.
