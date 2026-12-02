# wp-fast

A fast, agent-friendly command-line alternative to LocalWP. It creates and runs local WordPress sites from the terminal, and includes an MCP server so AI agents can manage sites, databases, and WordPress admin tasks.

> Status: early development.

## Development

```sh
direnv allow      # or: nix develop
just              # list tasks
just build        # build ./bin/wpf
just check        # fmt + lint + test + build
```

See [AGENTS.md](AGENTS.md) for architecture and conventions.
