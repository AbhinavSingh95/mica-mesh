## Summary

<!-- What changes, and why. Link the issue: "Closes #123". -->

## Behaviour and design

<!-- User-visible changes, and any invariant this change protects. Say if it touches the wire protocol, cleanup, or the two-role model. -->

## Verification

<!-- List only the checks you ran, with results. -->

- [ ] `bazel test //...`
- [ ] Race detector, if the change touches shared state, goroutines, cancellation, or cleanup
- [ ] Manual check in a real terminal, if the change touches the guided screens
- [ ] Native runtime or two-Mac check, if the change needs real hardware (say which Mac)

## Documentation

- [ ] Updated `README.md` or `docs/` for changed behaviour, commands, or output
- [ ] No documentation change needed
