#! /bin/bash

set -e -o pipefail

# shellcheck source=/dev/null
source "${VOLSYNC_SHUTDOWN_LIB:-/mover-common/shutdown.sh}"

RSYNC_PID_FILE=/tmp/rsyncd.pid
CONTROL_FILE=/tmp/control/complete
CONTROL_FILE_SYMLINK_MUNGING_FILE=/tmp/control/symlink-munging-file
RSYNCD_CONF=/tmp/rsyncd.conf
STUNNEL_CONF=/tmp/stunnel.conf
# The VOLSYNC_* path overrides exist so the mover shell tests can run against a
# sandbox; the mover Job always uses the image defaults.
PSK_FILE="${VOLSYNC_KEY_DIR:-/keys}/psk.txt"
DISKRSYNC_TCP_BIN="${VOLSYNC_DISKRSYNC_TCP_BIN:-/diskrsync-tcp}"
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
  while [[ -f "${END_DEBUG_FILE}" && -z "${VOLSYNC_SHUTDOWN_SIGNAL}" ]]; do
    volsync_run sleep 10
  done

  echo ""
  echo "##################################################################"
  echo "Debug done, exiting."
  echo "##################################################################"
  volsync_run sleep 2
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

TARGET="${VOLSYNC_DATA_DIR:-/data}"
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
foreground = yes
output = /dev/stdout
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
    volsync_start_helper --noncritical tail -f "$RSYNC_LOG"

    rm -f "$CONTROL_FILE"
    rm -f "$CONTROL_FILE_SYMLINK_MUNGING_FILE"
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
foreground = yes
output = /dev/stdout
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

  volsync_start_helper "$DISKRSYNC_TCP_BIN" $BLOCK_TARGET --target --port 8888 --control-file $CONTROL_FILE
fi

##############################
## Start stunnel to wait for incoming connections
echo "Starting stunnel..."
volsync_start_helper stunnel "$STUNNEL_CONF"

##############################
## Wait for the control file to be created, signaling that we should
## terminate
echo "Waiting for control file to be created ($CONTROL_FILE)..."
while [[ ! -e $CONTROL_FILE && -z "${VOLSYNC_SHUTDOWN_SIGNAL}" ]]; do
    # A TERM arriving during this sleep is expected; the loop condition then
    # exits and the shutdown path below runs.
    volsync_run sleep 1 || true
    # Check completion before helper health. In block mode, diskrsync-tcp
    # writes the control file and then exits, so a successful finish and a
    # helper exit can occur almost together. The control file wins that race.
    if [[ -e $CONTROL_FILE ]]; then
        break
    fi
    # A stop signal during the sleep starts the normal shutdown path. Do not
    # report a helper failure for helpers that stop because of that signal.
    if volsync_shutdown_requested; then
        break
    fi
    # A required helper that dies leaves the control file uncreated. Fail now
    # instead of waiting for a transfer that cannot finish.
    if ! volsync_check_helpers; then
        echo "ERROR: a required helper exited before the transfer completed" >&2
        exit 1
    fi
done

# Give time for the rsync connection to finish, unless we are shutting down.
if ! volsync_shutdown_requested; then
    volsync_run sleep 5 || true
fi

# Before shutting down, read the symlink munging file if it exists, and process
if volsync_shutdown_requested; then
    echo "Shutdown requested, skipping symlink munging."
elif [[ -s $CONTROL_FILE_SYMLINK_MUNGING_FILE ]]; then
    echo "Symlink munging file found, processing..."
    #while read -r symlink; do
    while IFS= read -r symlink; do
        if volsync_shutdown_requested; then
            echo "Shutdown requested, stopping symlink munging."
            break
        fi
        symlinkfullpath="${TARGET}/${symlink}"
        echo "Processing symlink: ${symlinkfullpath}"

        symlink_uid_gid=""
        if [[ $PRIVILEGED_MOVER -ne 0 ]]; then
            # If privileged mover, save uid/gid of the symlink for later
            symlink_uid_gid=$(stat -c '%u:%g' "${symlinkfullpath}")
        fi

        munge-symlinks --unmunge "${symlinkfullpath}"

        if [[ $PRIVILEGED_MOVER -ne 0 && -n "${symlink_uid_gid}" ]]; then
            # If privileged mover, restore uid/gid of the symlink after unmunging
            chown -h "${symlink_uid_gid}" "${symlinkfullpath}"
        fi
    done < "$CONTROL_FILE_SYMLINK_MUNGING_FILE"
fi

##############################
## Terminate stunnel and any other helpers
echo "Shutting down..."
volsync_stop_helpers
echo "Stunnel completed shut down."

# A TERM arriving during the post-transfer sync kills it, which is expected on
# the shutdown path; without a shutdown signal a sync failure stays fatal.
sync_failed=0
if test -b $BLOCK_TARGET; then
    volsync_run_cleanup sync -f "$BLOCK_TARGET" || sync_failed=$?
else
    volsync_run_cleanup sync -f "$TARGET" || sync_failed=$?
fi
if [[ ${sync_failed} -ne 0 ]] && ! volsync_shutdown_requested; then
    exit "${sync_failed}"
fi
echo "Sync complete, exiting."

if volsync_shutdown_requested; then
    exit 143
fi
