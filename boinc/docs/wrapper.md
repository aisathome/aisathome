# The wrapper (`wrapper/`)

Part of [BOINC pilot app](../README.md).

The app's main program is BOINC's stock wrapper at tag `wrapper/26019` (commit `a2729486`), built
from source because the prebuilt binary on BOINC's release page links `libzip.so.4` dynamically:
it fails to load (`libzip.so.4 => not found`) on a host without libzip, as on clean Ubuntu 22.04
and 24.04, Debian 12 and 13, Fedora and Arch, where the task would end before the pilot starts.
The build is the same source with zlib and libzip linked statically:

```sh
boinc/wrapper/build.sh [--no-cache] [out-dir]   # default ~/.cache/aisathome-boinc/wrapper/26019-static
boinc/wrapper/build.sh --verify <wrapper>       # compare a binary with the pin, no build
boinc/wrapper/test/run-tests.sh <wrapper> [image ...]
```

`build.sh` builds the image in `Dockerfile`, which only downloads pinned sources: `debian:buster`
by digest (the base of BOINC's own release build, frozen on archive.debian.org, so its gcc 8.3 and
glibc 2.28 cannot change), BOINC by tag checked against its commit, zlib 1.3.1 and libzip 1.11.4 by
SHA-256. It then compiles in `docker run --network none` (`build-inside.sh`): zlib and libzip as
static archives (libzip with deflate only: the wrapper's `<unzip_input>` and `<zip_output>` need
nothing else, and `job.xml` uses no zip at all), then BOINC's `api`, `lib` and `zip` libraries and
`samples/wrapper` with the flags of BOINC's release build for x64 apps (`-O3`,
`-static-libstdc++ -s`) plus `-static-libgcc`. The fixed host name (`boinc-build`), path and
`SOURCE_DATE_EPOCH` make the output bit for bit the same on any machine with Docker: `build.sh`
compares it with `expected.sha256` and exits 1 when it differs. `BUILDINFO.txt` beside the binary
records the sources, the toolchain packages, the libraries it needs (glibc's `libc`, `libm`,
`libpthread` and the loader, nothing else) and the highest symbol version (`GLIBC_2.14`). A change to
the recipe that changes the binary changes `expected.sha256` in the same commit, and the new
binary needs a new physical name and signature in a new app version.

`test/run-tests.sh` runs the binary standalone (no BOINC client, `--network none`) in clean images,
by default Ubuntu 22.04 and 24.04, Debian 12 and 13, and the latest Fedora and Arch, and prints one
row per image; it exits 1 when a check failed. Each container runs four jobs (`test/in-container.sh`):
`job.xml`'s shape (`$GPU_DEVICE_NUM` in `<setenv>`, `boinc_resolve()` of soft-link files,
`--passthrough_child`, checkpoint and fraction files; a shell script stands in for the pilot and
records what it got), `<zip_output>` and `<unzip_input>` (libzip writing and reading), and
`<time_limit>` (the task gets SIGTERM and the wrapper reports success). Not covered: the wrapper
under a real client (shared memory, suspend and resume, the client's quit). CI builds the wrapper,
checks its SHA-256 and runs these tests (the `wrapper` job).
