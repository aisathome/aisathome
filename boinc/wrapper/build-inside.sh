#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Runs inside the image from ./Dockerfile (build.sh starts it with --network none): zlib and a
# minimal libzip as static archives in /opt/deps, then BOINC's api, lib and zip libraries and the
# wrapper with the flags of BOINC's CI build-release job (x64 apps), plus -static-libgcc and the
# static deps first on the library path. Writes /out/wrapper_26019_x86_64-pc-linux-gnu and
# /out/BUILDINFO.txt.
set -euo pipefail
jobs="${JOBS:-6}"
deps=/opt/deps
out=/out
cd /build
SOURCE_DATE_EPOCH="$(git -C boinc log -1 --format=%ct)"
export SOURCE_DATE_EPOCH LC_ALL=C TZ=UTC

# zlib: static only.
(cd zlib && CFLAGS="-O2 -fPIC" ./configure --static --prefix="$deps" >/dev/null \
  && nice -n 19 make -j"$jobs" >/dev/null && make install >/dev/null)

# libzip: static, deflate (zlib) only. No bzip2/lzma/zstd methods and no AES encryption: the
# wrapper's <unzip_input>/<zip_output> (zip/boinc_zip.cpp) uses neither, and the pilot's job.xml
# uses no zip at all.
cmake -S libzip -B libzip/b -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX="$deps" \
  -DBUILD_SHARED_LIBS=OFF -DCMAKE_POSITION_INDEPENDENT_CODE=ON \
  -DZLIB_INCLUDE_DIR="$deps/include" -DZLIB_LIBRARY="$deps/lib/libz.a" \
  -DENABLE_BZIP2=OFF -DENABLE_LZMA=OFF -DENABLE_ZSTD=OFF \
  -DENABLE_OPENSSL=OFF -DENABLE_GNUTLS=OFF -DENABLE_MBEDTLS=OFF -DENABLE_COMMONCRYPTO=OFF \
  -DENABLE_WINDOWS_CRYPTO=OFF \
  -DBUILD_TOOLS=OFF -DBUILD_REGRESS=OFF -DBUILD_OSSFUZZ=OFF -DBUILD_EXAMPLES=OFF -DBUILD_DOC=OFF \
  >/dev/null
nice -n 19 make -C libzip/b -j"$jobs" >/dev/null
cmake --build libzip/b --target install >/dev/null  # buster: CMake 3.13 has no --install
# Only archives in $deps/lib, so -L$deps/lib can only resolve -lzip and -lz statically.
if find "$deps/lib" -name '*.so*' | grep -q .; then echo "shared object in $deps/lib" >&2; exit 1; fi

# BOINC: CI's x64 apps flags (linux.yml build-release), apps only. --enable-boinczip makes
# configure take libzip's flags from pkg-config (CI gets them from /usr/include instead).
cd boinc
export PKG_CONFIG_PATH="$deps/lib/pkgconfig"
export CFLAGS="-O3"
export CXXFLAGS="-O3 -std=c++11"
export LDFLAGS="-static-libstdc++ -static-libgcc -s -L$deps/lib"
export RELEASE_ARCH=x86_64
./_autosetup >/dev/null 2>&1
./configure --enable-apps --enable-boinczip --disable-server --disable-client --disable-manager \
  --disable-shared --enable-static >/dev/null
make svn_version.h >/dev/null 2>&1  # records the commit, host name and path; both fixed by build.sh
for d in api lib zip; do nice -n 19 make -j"$jobs" -C "$d" >/dev/null; done
wrel="$(sed -nE 's/^WRAPPER_RELEASE=([0-9]+)$/\1/p' configure.ac)"
nice -n 19 make -C samples/wrapper WRAPPER_RELEASE_VERSION="$wrel" >/dev/null
bin="samples/wrapper/wrapper_${wrel}_x86_64-pc-linux-gnu"

install -m 0755 "$bin" "$out/"
b="$out/$(basename "$bin")"
{
  echo "file: $(basename "$b")"
  echo "sha256: $(sha256sum "$b" | cut -d' ' -f1)"
  echo "bytes: $(stat -c %s "$b")"
  echo "SOURCE_DATE_EPOCH: $SOURCE_DATE_EPOCH"
  echo
  echo "== sources"; cat /sources.txt
  echo
  echo "== file"; file -b "$b"
  echo
  echo "== NEEDED"; readelf -d "$b" | sed -nE 's/.*\(NEEDED\).*\[(.*)\]/\1/p'
  echo
  echo "== highest symbol versions required"
  readelf -V "$b" | grep -oE '(GLIBC|GCC|GLIBCXX|CXXABI)_[0-9.]+' | sort -t_ -k2 -V -u | sort -V | tail -n 5
  echo
  echo "== ldd (in the build image, buster, glibc $(ldd --version | head -1 | awk '{print $NF}'))"
  ldd "$b" | sed 's/ (0x[0-9a-f]*)//'  # without the load addresses, which change every run
  echo
  echo "== libzip and zlib symbols inside (defined, from the static archives)"
  echo "zip_open: $(nm -D "$b" 2>/dev/null | grep -c ' zip_open$' || true) dynamic imports (want 0)"
  echo
  echo "== toolchain packages (debian buster, archive.debian.org)"; cat /toolchain-packages.txt
} > "$out/BUILDINFO.txt"
chown -R "${OUT_OWNER:-0:0}" "$out"
echo "built $b"
