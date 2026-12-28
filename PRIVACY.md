# Privacy and data handling

Fased runs on your computer or a self-hosted server. It does not send background usage analytics, session recordings or crash reports. Using a network feature can still disclose data to the service that performs it.

## Local storage and access

- The instance stores workspace settings, task history, journals and chat history locally. An enabled market recorder also writes trades and order book data to disk.
- The signer runs separately from the workspace. Wallet signing requires access to protected keys and the applicable authorization. Granting access to a model or a data feed does not authorize a transaction.
- Provider credentials use OS protection where available. Check the provider's storage status before relying on persistence. Protect the host account, data directory and any backups. Review exports and diagnostic files before sharing them.

## Network activity

- **Markets and wallets.** Market feeds and news sources receive requests for the data you view. RPC services can see queried addresses and submitted transactions. Hyperliquid and Lighter API wallets, Solana and Polymarket use their respective networks. Public ledger activity can remain visible after you remove a wallet locally.
- **Chat and tools.** A remote model receives the prompt and any context sent with it. Model requests and tool access have separate permissions. Check what an MCP server or external tool will receive before approving an action.
- **Sharing approvals.** A remote sharing approval applies to the selected connection, model, purpose, destination and reviewed fields. Other jobs matching those terms can use it. Approval ends after one hour, on Core restart or when revoked in **Settings → Permissions**, whichever comes first. A longer Task grant does not renew sharing. Revocation stops future authorized disclosure and cannot recall data already sent.
- **Notifications.** Enabled Telegram and webhook destinations receive the messages sent to them. Consider who can read a destination before including account or task information.
- **Updates.** Release checks contact GitHub. Network services can observe connection metadata such as your IP address. Automatic is the default preference. Check **Settings → Updates** for **Automatic updates active** or choose Manual. Managed packages follow their package manager.

See [installation and protection](docs/install.md) and [updates and recovery](docs/updates.md) for operational details.
