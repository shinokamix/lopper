#!/bin/sh
set -eu
export LOPPER_INSTALL_DIR="$RUNNER_TEMP/bin"

LOPPER_VERSION=0.1.0-rc.1 sh install.sh
version=$("$LOPPER_INSTALL_DIR/lopper" --version)
case "$version" in
*" 0.1.0-rc.1 "*) ;;
*) echo "LOPPER_VERSION=0.1.0-rc.1 installed $version" && exit 1 ;;
esac

mkdir -p "$RUNNER_TEMP/other"
printf '#!/bin/sh\n' >"$RUNNER_TEMP/other/lopper"
chmod +x "$RUNNER_TEMP/other/lopper"
unset LOPPER_VERSION
latest=$(curl -fsSI -o /dev/null -w '%{redirect_url}' https://github.com/shinokamix/lopper/releases/latest)
expected=${latest##*/v}
PATH="$RUNNER_TEMP/other:$PATH" sh install.sh >"$RUNNER_TEMP/out"
cat "$RUNNER_TEMP/out"

version=$("$LOPPER_INSTALL_DIR/lopper" --version)
case "$version" in
*" $expected "*) ;;
*) echo "expected latest release $expected, got $version" && exit 1 ;;
esac
grep -qF "$RUNNER_TEMP/other/lopper comes first in your PATH" "$RUNNER_TEMP/out" ||
	{ echo "no warning about $RUNNER_TEMP/other/lopper" && exit 1; }
test "$(ls -A "$LOPPER_INSTALL_DIR")" = lopper || { echo "a staging file is left" && exit 1; }
