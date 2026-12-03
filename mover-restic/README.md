# Restic-based data mover

## Modifications to restic

By default, restic incorporates an optimized sha256 routine via the
`github.com/minio/sha256-simd` which is a drop-in replacement for
`crypto/sha256`. Unfortunately, this interferes with the ability to build a FIPS
compatible version of restic.

The vendored `restic` and `minio-go` sources are prepared by
[`update-restic-to.sh`](update-restic-to.sh) before they are committed; the
container build compiles them directly. The script clones the requested restic
tag and the minio-go version from restic's `go.mod`, rewrites their imports to
use `crypto/sha256`, and records both versions in
[`SOURCE_VERSIONS`](SOURCE_VERSIONS).

To update restic, from the repository root:

```console
./mover-restic/update-restic-to.sh <tag>
```
