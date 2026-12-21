#! /bin/bash

set -e -o pipefail

RSYNC_PID_FILE=/tmp/rsyncd.pid
CONTROL_FILE=/tmp/control/complete
RSYNCD_CONF=/tmp/rsyncd.conf
STUNNEL_CONF=/tmp/stunnel.conf
STUNNEL_PID_FILE=/tmp/stunnel.pid
PSK_FILE=/keys/psk.txt
RSYNC_LOG=/tmp/rsyncd.log
IPV6_DISABLED=$(cat /sys/module/ipv6/parameters/disable)

SCRIPT_FULLPATH="$(realpath "$0")"
SCRIPT="$(basename "$SCRIPT_FULLPATH")"
SCRIPT_DIR="$(dirname "$SCRIPT_FULLPATH")"

# Do not do this debug mover code if this is already the
# mover script copy in /tmp
if [[ $DEBUG_MOVER -eq 1 && "$SCRIPT_DIR" != "/tmp" ]]; then
  MOVER_SCRIPT_COPY="/tmp/$SCRIPT"
  cp "$SCRIPT_FULLPATH" "$MOVER_SCRIPT_COPY"

  END_DEBUG_FILE="/tmp/exit-debug-if-removed"
  touch $END_DEBUG_FILE

  echo ""
  echo "##################################################################"
  echo "DEBUG_MOVER is enabled, this pod will sleep indefinitely."
  echo ""
  echo "The mover script that would normally run has been copied to"
  echo "$MOVER_SCRIPT_COPY".
  echo ""
  echo "To debug, you can modify this file and run it with:"
  echo "$MOVER_SCRIPT_COPY" "$@"
  echo ""
  echo "If you wish to exit this pod after debugging, delete the"
  echo "file $END_DEBUG_FILE from the system."
  echo "##################################################################"

  # Wait for user to delete the file before exiting
  while [[ -f "${END_DEBUG_FILE}" ]]; do
    sleep 10
  done

  echo ""
  echo "##################################################################"
  echo "Debug done, exiting."
  echo "##################################################################"
  sleep 2
  exit 0
fi

cd "$SCRIPT_DIR"

STUNNEL_LISTEN_PORT=:::8000
# If IPv6 is in disable state, the output would be "1"
if [[ $IPV6_DISABLED -eq 1 ]]; then
    STUNNEL_LISTEN_PORT=8000
fi

if [[ ! -r $PSK_FILE ]]; then
    echo "ERROR: Pre-shared key not found - $PSK_FILE"
    exit 1
fi

TARGET="/data"
BLOCK_TARGET="/dev/block"

if [[ ! -d $TARGET ]] && ! test -b $BLOCK_TARGET; then
    echo "ERROR: target location not found"
    exit 1
fi

SSLVERSIONMIN="sslVersionMin = TLSv1.3"
if [[ -n ${SSL_VERSION_MIN} ]]; then
    # Append sslVersionMin to stunnel conf
    SSLVERSIONMIN="sslVersionMin = ${SSL_VERSION_MIN}"
fi

# Resolve profile group names against the OpenSSL build in this mover image.
# Do not use OpenSSL's optional-group prefix: it is not supported by all
# OpenSSL versions and can leave the server with no usable groups.
STUNNEL_CURVES=""
if [[ -n ${SSL_GROUPS:-} ]]; then
    if ! supported_groups="$(openssl list -all-tls-groups -tls1_3 2>/dev/null)"; then
        echo "ERROR: Could not list TLS 1.3 groups supported by this mover image; cannot apply SSL_GROUPS." >&2
        exit 1
    fi

    IFS=':' read -r -a requested_groups <<< "$SSL_GROUPS"
    IFS=':' read -r -a image_groups <<< "$supported_groups"
    matched_groups=()
    for group in "${requested_groups[@]}"; do
        [[ -n "$group" ]] || continue

        matched=0
        for image_group in "${image_groups[@]}"; do
            if [[ "${group,,}" == "${image_group,,}" ]]; then
                matched=1
                break
            fi
        done

        if [[ "$matched" -eq 1 ]]; then
            matched_groups+=("$group")
        else
            echo "WARNING: TLS group '${group}' from the OpenShift profile is not supported by this mover image and will be skipped." >&2
        fi
    done

    if [[ ${#matched_groups[@]} -eq 0 ]]; then
        echo "ERROR: None of the TLS groups in SSL_GROUPS are supported by this mover image; refusing to start with unrestricted defaults." >&2
        exit 1
    fi

    STUNNEL_CURVES="curves = $(IFS=:; echo "${matched_groups[*]}")"
fi

# Notes:
# Below we are setting ciphers = kPSK in stunnel.conf as we're already going
# to default to TLSv1.3 as the minimum.  The ciphers setting only applies to
# TLSv1.2 and below, but with ciphers = PSK startup will still run a "per-day"
# regeneration job that will regenerate DH parameters - we can bypass this
# by setting ciphers = kPSK to avoid any Kx=DH ciphers.

if [[ -d $TARGET ]]; then
    ##############################
    ## Filesystem volume, use rsync
    echo "Destination PVC volumeMode is filesystem"

    mkdir -p "$(dirname "$CONTROL_FILE")"

    ##############################
    ## Set up rsync config

    if [[ $PRIVILEGED_MOVER -ne 0 ]]; then
        RSYNC_UID="uid = 0"
        RSYNC_GID="gid = *"
    else
        RSYNC_UID=""
        RSYNC_GID=""
    fi

    cat - > "$RSYNCD_CONF" <<RSYNCD_CONF
pid = $RSYNC_PID_FILE
address = 127.0.0.1
log file = $RSYNC_LOG
max verbosity = 10
use chroot = false
numeric ids = true
munge symlinks = true
open noatime = true
reverse lookup = false
transfer logging = true
read only = false
$RSYNC_UID
$RSYNC_GID

[data]
comment = PVC data
path = $TARGET

[control]
comment = Control files for signaling
path = $(dirname $CONTROL_FILE)
RSYNCD_CONF

    ##############################
    ## Set up stunnel config
    cat - > "$STUNNEL_CONF" <<STUNNEL_CONF
; Global options
debug = debug
foreground = no
output = /dev/stdout
pid = $STUNNEL_PID_FILE
socket = l:SO_KEEPALIVE=1
socket = l:TCP_KEEPIDLE=180
socket = r:SO_KEEPALIVE=1
socket = r:TCP_KEEPIDLE=180
syslog = no

[rsync]
ciphers = kPSK
PSKsecrets = $PSK_FILE
$SSLVERSIONMIN
$STUNNEL_CURVES
; Port to listen for incoming connections from remote
accept = $STUNNEL_LISTEN_PORT
; We are the server
client = no
; When we get an incoming connection, spawn rsync to handle it
exec = /usr/bin/rsync
execargs = rsync --server --daemon --config=$RSYNCD_CONF .
STUNNEL_CONF

    ##############################
    ## Print version information
    rsync --version
    stunnel -version "$STUNNEL_CONF"

    ##############################
    ## Tail rsync log to stdout so it shows in pod logs
    touch "$RSYNC_LOG"
    tail -f "$RSYNC_LOG" &
    TAIL_PID="$!"

    rm -f "$CONTROL_FILE"
fi

if test -b $BLOCK_TARGET; then
    ##############################
    ## block volume, use diskrsync-tcp
    echo "Destination PVC volumeMode is block"

    ##############################
    ## Set up stunnel config
    cat - > "$STUNNEL_CONF" <<STUNNEL_CONF
; Global options
debug = debug
foreground = no
output = /dev/stdout
pid = $STUNNEL_PID_FILE
socket = l:SO_KEEPALIVE=1
socket = l:TCP_KEEPIDLE=180
socket = r:SO_KEEPALIVE=1
socket = r:TCP_KEEPIDLE=180
syslog = no

[diskrsync]
ciphers = kPSK
PSKsecrets = $PSK_FILE
$SSLVERSIONMIN
$STUNNEL_CURVES
; Port to listen for incoming connections from remote
accept = $STUNNEL_LISTEN_PORT
; We are the server
client = no
connect = 8888
#exec = /diskrsync-tcp
#execargs = diskrsync-tcp $BLOCK_TARGET --target --port 8888 --control-file $CONTROL_FILE
STUNNEL_CONF

  /diskrsync-tcp $BLOCK_TARGET --target --port 8888 --control-file $CONTROL_FILE&
fi

##############################
## Start stunnel to wait for incoming connections
echo "Starting stunnel..."
stunnel "$STUNNEL_CONF"

##############################
## Wait for the control file to be created, signaling that we should
## terminate
echo "Waiting for control file to be created ($CONTROL_FILE)..."
while [[ ! -e $CONTROL_FILE ]]; do
    sleep 1
done

sleep 5  # Give time for the rsync connection to finish

UNMUNGE_FAILED=0
if [[ -d $TARGET ]] && ! test -b $BLOCK_TARGET && [[ ${DISABLE_RSYNC_TLS_UNMUNGE:-0} != 1 ]]; then
    # Buffer find's NUL-delimited results so its exit status is checked and the
    # loop runs in this shell (not in a pipeline subshell). find -P does not
    # follow symlinked directories.
    SYMLINK_LIST=$(mktemp)
    SYMLINK_TARGET_FILE=$(mktemp)
    if ! find -P "$TARGET" -type d -name lost+found -prune -o -type l -print0 > "$SYMLINK_LIST"; then
        echo "ERROR: Failed to enumerate destination symlinks under $TARGET" >&2
        UNMUNGE_FAILED=1
    else
        while IFS= read -r -d '' symlink; do
            if ! readlink -z -- "$symlink" > "$SYMLINK_TARGET_FILE" ||
                ! IFS= read -r -d '' symlink_target < "$SYMLINK_TARGET_FILE"; then
                echo "ERROR: Failed to read destination symlink: $symlink" >&2
                UNMUNGE_FAILED=1
                continue
            fi

            # The daemon-munged marker is a leading target prefix. Leave
            # already-unmunged links (including their ownership) untouched.
            if [[ $symlink_target != /rsyncd-munged/* ]]; then
                continue
            fi

            symlink_uid_gid=""
            if [[ $PRIVILEGED_MOVER -ne 0 ]] &&
                ! symlink_uid_gid=$(stat -c '%u:%g' -- "$symlink"); then
                echo "ERROR: Failed to read ownership of destination symlink: $symlink" >&2
                UNMUNGE_FAILED=1
                continue
            fi

            if ! munge-symlinks --unmunge "$symlink" > /dev/null; then
                echo "ERROR: munge-symlinks failed for destination symlink: $symlink" >&2
                UNMUNGE_FAILED=1
                continue
            fi

            if [[ $PRIVILEGED_MOVER -ne 0 ]] &&
                ! chown -h "$symlink_uid_gid" -- "$symlink"; then
                echo "ERROR: Failed to restore ownership of symlink: $symlink" >&2
                UNMUNGE_FAILED=1
            fi
        done < "$SYMLINK_LIST"
    fi
    rm -f "$SYMLINK_LIST" "$SYMLINK_TARGET_FILE"
fi

##############################
## Terminate stunnel
echo "Shutting down..."
kill -TERM "$(<"$STUNNEL_PID_FILE")"
if [[ -d $TARGET ]]; then
    kill -TERM "$TAIL_PID"
fi
wait
echo "Stunnel completed shut down."

if test -b $BLOCK_TARGET; then
    sync -f $BLOCK_TARGET
else
    sync -f $TARGET
fi

if [[ $UNMUNGE_FAILED -ne 0 ]]; then
    echo "ERROR: Failed to unmunge one or more destination symlinks." >&2
    exit 1
fi

echo "Sync complete, exiting."
