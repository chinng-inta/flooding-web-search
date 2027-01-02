#!/bin/sh
# flooding-web-searchを起動し、画面を開く。
exec "$(dirname "$0")/fws" start "$@"
