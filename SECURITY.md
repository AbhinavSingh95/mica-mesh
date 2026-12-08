# Security policy

## Supported versions

Mica Mesh is an MVP. Only the latest commit on `main` and the latest release candidate get fixes. There is no signed, published release yet.

## Security model

Mica Mesh is for a trusted local network. Know these limits before you run it:

- **No authentication.** The Controller and Agents do not authenticate peers. The Chat Completions API does not authenticate clients.
- **No encryption on the mesh.** gRPC traffic between the Controller and Agents is not encrypted.
- **The API listens on loopback by default.** `--http-listen` can expose it on the LAN. Do this only on a network that you trust.
- **The mesh and API listeners accept connections from the LAN.** Use `--local` to keep a role on loopback.
- **The model runtime listens only on loopback.** The Agent starts it with an explicit argument list, never through a shell.
- **The model download is pinned.** Setup downloads one model over HTTPS and checks its size and SHA-256 digest before use.

Do not expose a Controller, an Agent, or the API to the internet or to an untrusted network.

## Report a vulnerability

Report vulnerabilities privately. Use **Report a vulnerability** on the repository's **Security** tab. Do not open a public issue, pull request, or discussion.

Include:

- The affected version (`mica-mesh version`) or commit.
- The steps to reproduce the problem, and its impact.
- Any proof of concept, logs, or configuration that helps. Remove secrets and personal data first.

We will acknowledge your report, agree a fix and a disclosure date with you, and credit you unless you ask us not to.
