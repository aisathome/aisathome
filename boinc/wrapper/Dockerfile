# SPDX-License-Identifier: Apache-2.0
#
# Build environment for BOINC's wrapper 26019 with libzip and zlib linked statically.
# build.sh builds this image (downloads only) and compiles in a separate `docker run` with
# --network none and CPU/memory limits. Everything here is pinned:
#   - debian:buster by digest, as BOINC's own CI (.github/workflows/linux.yml, build-release);
#     buster is frozen on archive.debian.org, so the toolchain packages cannot change; glibc 2.28
#     keeps the binary loadable on far older systems than Ubuntu 22.04 / Debian 12.
#   - BOINC at tag wrapper/26019, checked against its commit hash.
#   - zlib 1.3.1 and libzip 1.11.4 tarballs by SHA-256 (same bytes from GitHub and from
#     zlib.net/fossils resp. libzip.org, checked 2026-11-25). libzip 1.12 needs CMake 3.14; buster
#     has 3.13.
FROM debian@sha256:58ce6f1271ae1c8a2006ff7d3e54e9874d839f573d8009c20154ad0f2fb0a225

ARG BOINC_TAG=wrapper/26019
ARG BOINC_COMMIT=a272948657585e5ddc67bd4cbe9ceb8cc4f661b5
ARG ZLIB_VERSION=1.3.1
ARG ZLIB_SHA256=9a93b2b7dfdac77ceba5a558a580e74667dd6fede4585b91eefb60f03b72df23
ARG LIBZIP_VERSION=1.11.4
ARG LIBZIP_SHA256=8a247f57d1e3e6f6d11413b12a6f28a9d388de110adc0ec608d893180ed7097b

RUN printf '%s\n' \
      'deb http://archive.debian.org/debian buster main' \
      'deb http://archive.debian.org/debian-security buster/updates main' > /etc/apt/sources.list \
 && apt-get -qq update \
 && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      build-essential m4 pkg-config autoconf automake libtool git cmake ca-certificates curl xz-utils file \
 && rm -rf /var/lib/apt/lists/* \
 && dpkg-query -W -f '${Package} ${Version}\n' > /toolchain-packages.txt

WORKDIR /build
RUN curl -fsSLo zlib.tar.gz "https://github.com/madler/zlib/releases/download/v${ZLIB_VERSION}/zlib-${ZLIB_VERSION}.tar.gz" \
 && echo "${ZLIB_SHA256}  zlib.tar.gz" | sha256sum -c - \
 && curl -fsSLo libzip.tar.xz "https://github.com/nih-at/libzip/releases/download/v${LIBZIP_VERSION}/libzip-${LIBZIP_VERSION}.tar.xz" \
 && echo "${LIBZIP_SHA256}  libzip.tar.xz" | sha256sum -c - \
 && mkdir zlib libzip \
 && tar -xzf zlib.tar.gz -C zlib --strip-components=1 \
 && tar -xJf libzip.tar.xz -C libzip --strip-components=1 \
 && rm zlib.tar.gz libzip.tar.xz

# The commit check is what pins the source: a moved tag fails here.
RUN git init -q boinc \
 && git -C boinc remote add origin https://github.com/BOINC/boinc.git \
 && git -C boinc fetch -q --depth 1 origin "refs/tags/${BOINC_TAG}:refs/tags/${BOINC_TAG}" \
 && git -C boinc -c advice.detachedHead=false checkout -q "${BOINC_COMMIT}" \
 && test "$(git -C boinc rev-parse HEAD)" = "${BOINC_COMMIT}" \
 && printf 'BOINC %s %s\nzlib %s %s\nlibzip %s %s\n' "${BOINC_TAG}" "${BOINC_COMMIT}" \
      "${ZLIB_VERSION}" "${ZLIB_SHA256}" "${LIBZIP_VERSION}" "${LIBZIP_SHA256}" > /sources.txt

COPY build-inside.sh /build-inside.sh
