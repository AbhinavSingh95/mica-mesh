# Contributing to Mica Mesh

Thank you for helping. This guide explains the scope, the workflow, and what a change needs before review. The [development guide](docs/development.md) covers the build, tests, and tooling.

## Scope

Mica Mesh is inference infrastructure for a trusted LAN. Keep changes inside that scope:

- **The mesh owns** Agent membership, capacity, request validation and routing, inference, streaming, and cleanup.
- **Applications own** conversation history, persistent memory, retrieval, context selection, and workflows. The mesh accepts the messages an application sends, but it does not store conversations.
- **The CLI is for** setup, operation, diagnosis, and quick inference checks. It is not a chat application.
- **There are exactly two roles:** Controller and Agent. Each role runs in its own process and terminal.

Open an issue before you start a large change or anything that widens this scope, such as authentication, a request queue, or several models. The MVP leaves these out on purpose.

## Workflow

1. Open an issue, or comment on one, so the change has an agreed goal.
2. Create a branch from `main`.
3. Make one focused change. Do not mix it with unrelated clean-up, renames, or dependency upgrades.
4. Add or update tests and documentation in the same change.
5. Run the checks below.
6. Open a pull request and complete its template.

## Before you open a pull request

```sh
bazel build //cmd/mica-mesh:mica-mesh
bazel test //...
```

- Run the race detector when you change shared state, goroutines, cancellation, or cleanup. The [development guide](docs/development.md) gives the command.
- Format Go and Bazel files with the pinned tools. `bazel test //...` includes the format check.
- Update the published guides in `docs/` when behaviour, commands, or output change.
- Report only checks that you ran. If a check needs hardware you do not have, say so in the pull request.

CI runs the same build and tests on Apple silicon, the race detector, and an Intel Controller smoke check.

## Engineering standards

- **Write direct, concrete code.** Add an interface, wrapper, or framework only for a present requirement, and state that requirement in the pull request.
- **Make ownership visible.** Every goroutine has an owner, an end condition, and a way for the owner to see it finish. Every blocking call can be cancelled or has a bound.
- **Pass `context.Context` first** for request-scoped work and keep its cancellation and deadline. Cleanup after cancellation may use a separate, strictly bounded context.
- **Return errors for expected failures.** Add context with `%w`, and classify errors with `errors.Is` and `errors.As`, not string matching. Each user-facing error names one recovery step.
- **Keep I/O bounded.** Stream incrementally and honour backpressure. Never buffer a whole answer.
- **Keep stdout for generated text.** Diagnostics go to stderr. Do not log prompts, generated responses, or credentials by default.
- **Treat the Protobuf schema as a wire contract.** Keep field numbers stable and reserve removed ones.
- **Remove dead code** that a change makes obsolete.
- **Do not commit** generated protocol code, build outputs, models, runtime binaries, or caches.

## Tests

Test behaviour that a user or caller can observe. Use the fake runtime at the runtime boundary, temporary files, and ephemeral loopback ports. Tests must not need a GPU, a model download, multicast, the public network, or a second machine. For a bug fix, add a regression test that fails before the fix when practical.

## Writing style

Write user messages, CLI help, diagnostics, and documentation in plain technical English. Aim for about 80% of [ASD-STE100](https://www.asd-ste100.org/) Simplified Technical English:

- Use short sentences, active voice, and one idea per sentence.
- Give direct instructions.
- Use the same term for the same thing: Controller, Agent, runtime, model, mesh.
- Keep exact command names, identifiers, and quoted output unchanged.

## Commit messages

Write the subject in the imperative mood and sentence case, without a trailing full stop, for example `Keep the Agent in its workspace until a runtime starts`. Keep it under about 72 characters. In the body, explain what changed and why, in short paragraphs.

## Reporting problems

- **Bugs:** open an issue with the bug report form. Include `mica-mesh version` and `mica-mesh doctor --verbose` output.
- **Security issues:** follow [SECURITY.md](SECURITY.md). Do not open a public issue.

By contributing, you agree that your contributions are licensed under the [Apache License 2.0](LICENSE).
