#!/usr/bin/env bash
# Monitors WhatsApp Bridge and sends notification on logout

LOG_FILE="${WA_DATA_DIR:-$HOME/.local/share/wa}/bridge.log"
readonly NTFY="/opt/homebrew/bin/ntfy"
readonly NTFY_TOPIC="backups"
readonly NTFY_CREDENTIALS_FILE="$HOME/.config/ntfy/credentials"
readonly NTFY_USER="backup-service"
readonly PUSHOVER_CREDENTIALS_FILE="$HOME/.config/pushover/credentials"

ntfy_notify() {
  local title="$1" message="$2" priority="${3:-4}"
  local credentials
  credentials="$(grep -m1 "^${NTFY_USER}:" "$NTFY_CREDENTIALS_FILE" 2>/dev/null)" || return 0
  "$NTFY" publish -u "$credentials" --title "$title" -p "$priority" \
    "$NTFY_TOPIC" "$message" >/dev/null 2>&1 || true
}

pushover_notify() {
  local title="$1" message="$2"
  local token user
  token="$(grep -m1 '^token=' "$PUSHOVER_CREDENTIALS_FILE" 2>/dev/null | cut -d= -f2)" || return 0
  user="$(grep -m1 '^user=' "$PUSHOVER_CREDENTIALS_FILE" 2>/dev/null | cut -d= -f2)" || return 0
  curl -s --form-string "token=$token" --form-string "user=$user" \
    --form-string "title=$title" --form-string "message=$message" \
    --form-string "priority=1" \
    https://api.pushover.net/1/messages.json >/dev/null 2>&1 || true
}

tail -F "$LOG_FILE" 2>/dev/null | while read -r line; do
    if echo "$line" | grep -qi "logged out\|scan QR code"; then
        osascript -e 'display notification "WhatsApp Session abgelaufen - QR-Code scannen!" with title "WhatsApp Bridge"'
        ntfy_notify "WhatsApp Bridge ausgeloggt" \
          "Session auf $(/usr/sbin/scutil --get LocalHostName 2>/dev/null || hostname -s) abgelaufen. QR-Code scannen um neu einzuloggen."
        pushover_notify "WhatsApp Bridge ausgeloggt" \
          "Session auf $(/usr/sbin/scutil --get LocalHostName 2>/dev/null || hostname -s) abgelaufen. QR-Code scannen um neu einzuloggen."
    fi
done
