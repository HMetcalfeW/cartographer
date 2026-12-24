# The build context holds LICENSE, NOTICE and one binary per platform, at
# <os>/<arch>/cartographer, as GoReleaser lays it out. `make docker` builds such
# a context under build/.
#
# The image has no shell, BusyBox or package manager: its files are put together
# under /rootfs and copied into an empty image.
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS root
# fontconfig, glib and graphviz depend on /bin/sh for their install scripts. The
# empty package no-shell meets that dependency. It is not signed, so it has an
# apk add of its own, with no network and no repositories: --allow-untrusted
# must not reach the packages of Alpine.
# With no shell, --no-scripts, and the two steps that matter are run by hand.
# dot -c records the Graphviz plugins. fc-cache fills the font cache, which no
# user can write when the container runs. fontconfig compares each font folder's
# time with the cache down to the nanosecond, and a layer keeps whole seconds, so
# set whole seconds first.
# Scanners need the release files to know which advisories apply.
RUN apk mkpkg --info name:no-shell --info version:1-r0 --info arch:noarch --info provides:/bin/sh \
        --info 'description:Meets the dependency on a shell without one' --info license:Apache-2.0 \
        --output /tmp/no-shell.apk \
    && apk add --root /rootfs --initdb --no-network --repositories-file /dev/null \
        --allow-untrusted /tmp/no-shell.apk \
    && apk add --root /rootfs --no-cache --no-scripts --keys-dir /etc/apk/keys \
        --repositories-file /etc/apk/repositories \
        ca-certificates-bundle graphviz font-liberation \
    && cp /etc/os-release /etc/alpine-release /rootfs/etc/ \
    && chroot /rootfs dot -c \
    && find /rootfs/usr/share/fonts -type d -exec touch -d @1 {} + \
    && chroot /rootfs fc-cache -f

FROM scratch
COPY --from=root /rootfs /
COPY LICENSE NOTICE /usr/share/licenses/cartographer/
ARG TARGETPLATFORM
# The mode does not depend on the umask of whoever built the binary.
COPY --chmod=0755 $TARGETPLATFORM/cartographer /usr/local/bin/
WORKDIR /work
USER 65532:65532
ENTRYPOINT ["cartographer"]
