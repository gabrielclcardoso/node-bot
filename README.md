# Nym Node Monitoring Telegram Bot

An ultra-lightweight, high-reliability Telegram bot written in Go to monitor Nym mixnet/nym-nodes, track routing performance and stake saturation via the Nym Validator REST APIs, maintain crash-safe state, and alert operators with hysteresis.

Designed specifically to run under tight memory constraints (e.g., Oracle Cloud Always Free 1 GB RAM VMs), maintaining an active resident memory footprint of **< 16 MB RSS**.

---

## Features

- **Ultra-Low Memory Footprint**: Idles at ~12–16 MB RSS; compiled as a single static binary with zero external runtime dependencies.
- **Hysteresis State Machine**: Eliminates false-alarm alert spam by requiring 2 consecutive checks before transitioning between states (`HEALTHY` $\leftrightarrow$ `DEGRADED`), and sends trend-aware escalating reminders (`1h -> 3h -> 6h`) plus urgent score-drop alerts while a node remains down without improving.
- **Crash-Safe Persistence**: Atomic POSIX write-sync-rename protocol (`state.json.tmp` -> `fsync` -> `rename`) preventing state corruption on unexpected restarts or power cuts.
- **Silent Security Model**: Silently drops messages from unauthorized Telegram users without leaking presence, preventing reflection attacks or bot detection by port scanners.
- **Nym API V1/V2 Support**: Queries validator annotations, epoch reward parameters (cached 1h), and bonded node stakes (cached 2m) with strict timeouts and exponential backoff.
- **Systemd Hardening Ready**: Includes systemd unit file with strict sandboxing and `MemoryMax=28M` resource caps.

---

## Telegram Commands

| Command | Description |
| :--- | :--- |
| `/add <id...>` | Add one or more node IDs to the watchlist (validates active bond on Nym API). Supports comma or space separation (e.g. `/add 3182, 4055`). |
| `/del <id...>` | Remove one or more node IDs from the watchlist. |
| `/list` | Display all monitored nodes with status emoji (`✅ HEALTHY`, `⚠️ DEGRADED`, `🚨 UNREACHABLE`, `❓ UNKNOWN`), latest score, and saturation %. |
| `/status [id]` | Run an on-demand live routing score check for a specific node or all watchlist nodes. |
| `/saturation [id]` | Display operator pledge, delegate stake, total stake, and saturation % relative to current epoch parameters. |
| `/mute <id...> [dur]` | Mute reminders for one or more nodes (e.g., `/mute 3182 12h`, `/mute 3182 1d`), or omit duration to mute until recovery. |
| `/ack <id...>` | Acknowledge one or more nodes and mute reminders until recovery. |
| `/unmute <id...>` | Clear an active mute or acknowledgement and resume reminders. |
| `/help` | Show command reference and syntax. |

---

## Building from Source

### Prerequisites
- Go 1.23+ (manageable via `mise use -g go@latest`)
- `make`

### Commands
```bash
# Run unit tests and race detection
make test-race

# Build optimized static binary
make build-static

# Verify the binary is statically linked
file nym-node-bot
```

---

## Configuration

Configure the bot using environment variables or a `.env` file:

```bash
# Telegram settings
TELEGRAM_BOT_TOKEN="123456789:ABCdefGHIjklMNOpqrsTUVwxyz"
TELEGRAM_CHAT_ID="123456789"

# Optional settings (defaults shown)
DATA_PATH="/var/lib/nym-bot/state.json"
CHECK_INTERVAL="15m"
MIN_ROUTING_SCORE="0.95"
REMINDER_INTERVAL="1h,3h,6h"
REMINDER_MIN_IMPROVEMENT="0.01"
URGENT_DROP_DELTA="0.15"
NYM_API_URL="https://validator.nymtech.net"
MAX_WORKERS="3"
LOG_LEVEL="INFO"
```

---

## Deployment with Systemd

1. **Install binary**:
   ```bash
   make build-static
   sudo make install
   ```

2. **Create service user & config**:
   ```bash
   sudo useradd -r -s /usr/sbin/nologin nymbot
   sudo install -d -m 0700 /etc/nym-bot
   sudo cp deploy/nym-bot.env.example /etc/nym-bot/nym-bot.env
   sudo chmod 0600 /etc/nym-bot/nym-bot.env
   sudo chown -R nymbot:nymbot /etc/nym-bot
   sudo nano /etc/nym-bot/nym-bot.env
   ```

3. **Install & start systemd service**:
   ```bash
   sudo cp deploy/nym-bot.service /etc/systemd/system/
   sudo systemctl daemon-reload
   sudo systemctl enable --now nym-bot
   sudo systemctl status nym-bot
   ```

---

## License

GPL-3.0 - see [LICENSE](LICENSE).
