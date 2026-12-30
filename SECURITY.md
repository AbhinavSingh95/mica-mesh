# Security policy

## Supported versions

Mica Mesh is an MVP. Only the latest commit on `main` and the latest release candidate get fixes. There is no signed, published release yet.

## Security model

Trust the Controller operator and every Agent you invite. The Controller and the selected Agent can read the request and reply. Requests can include source code, file contents and tool output. Mica does not provide end-to-end encryption between your app and an Agent.

| Mode | Application access | Agent connection |
| --- | --- | --- |
| This device only | Loopback HTTP without a key | Loopback on the same device |
| Private LAN | Loopback HTTP on the Controller device | Invitation and mutual TLS 1.3 on one private IPv4 interface |
| Remote | HTTPS with an app or owner key | Invitation and mutual TLS 1.3 |
| Open LAN | HTTP without a key, loopback by default | Unencrypted and unauthenticated. Any reachable peer can join. |

Private LAN and named app keys require the latest development build. Select **Private LAN** explicitly for two devices. Older LAN commands and scripts still use Open LAN. Never expose Open LAN to the internet. Local processes can access the loopback API or administration port. Restrict host access to trusted users.

In [Connect](docs/cli.md#connect), press **P** to check both links. Mica uses the Controller's report about Agents. This check applies at launch. It cannot monitor traffic after another app takes over. Only use Controllers and Agents you trust.

### Invitations and keys

Transfer a single invitation file through a private channel that verifies the sender. The file works once for ten minutes. A private LAN invitation also identifies the Controller's certificate issuer. Mica trusts it only for that connection. It leaves the system trust store unchanged. Each Agent generates its own private key.

Use **P** on a private LAN Controller to check or revoke access. For a remote Controller, see [host setup](docs/api.md#remote-controller). Revocation stops an Agent on its next heartbeat or session expiry. It cannot take back data already sent.

Give each remote app its own [API key](docs/api.md#app-keys). Each key allows full inference access. Revocation blocks new requests. A request already accepted can finish. Restart the Controller after rotating the owner key. Rotate app keys separately.

### Data on disk

Mica keeps no chat history. Operations can record request IDs, model IDs, device details, timing, token counts, status and error codes. The remote Controller saves aggregate usage counts. Model runtimes may cache data in memory. Applications can store their own history, credentials and project files. Check the app before sharing private data.

Connect asks before [saving a key](docs/cli.md#saved-https-keys) in macOS Keychain or in LLM's private `keys.json` file. Separate local entries do not limit what an API key can do. Issue a different key for each app so you can revoke it independently. The LLM file contains the key in plain text. Protect the device and the private state directories. The model runtime listens on loopback. Managed downloads use HTTPS and a pinned size and SHA-256 digest.

## Report a vulnerability

Report vulnerabilities privately. Use **Report a vulnerability** on the repository's **Security** tab. Do not open a public issue, pull request, or discussion.

Include:

- The affected version (`mica-mesh version`) or commit.
- The steps to reproduce the problem, and its impact.
- Any proof of concept, logs, or configuration that helps. Remove secrets and personal data first.

We will acknowledge your report, agree a fix and a disclosure date with you, and credit you unless you ask us not to.
