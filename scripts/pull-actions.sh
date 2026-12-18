#!/usr/bin/env bash
set -euo pipefail

exec python3 "${ACTION_PATH:?ACTION_PATH is required}/scripts/sync-actions.py"
