# Contributing to Emitter

Thanks for helping improve `emitter`. Keep changes small, behavior-focused, and aligned with the package's synchronous core.

## Pull Requests

1. Fork the repository and create a branch from `main`.
2. Add or update tests for behavior changes.
3. Update README, examples, and godoc when public API behavior changes.
4. Run the project checks before opening the pull request:

```bash
task lint
task test
```

`task test` runs race-enabled tests for both the root module and `pool/`. `task lint` runs formatting, lint, and tidy checks across the same modules.

## Style

Use standard Go formatting. Run `gofmt` or `task fmt` before sending code. Keep the root module free of third-party runtime dependencies; optional async dispatch belongs in `pool/`.

## Bug Reports

Open an issue with:

- a short summary
- steps to reproduce
- a minimal code sample when possible
- expected behavior
- actual behavior

## License

By contributing, you agree that your contributions are licensed under the MIT License.
