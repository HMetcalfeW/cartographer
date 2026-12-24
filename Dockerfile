# The build context holds LICENSE, NOTICE and one binary per platform, at
# <os>/<arch>/cartographer, as GoReleaser lays it out. `make docker` builds such
# a context under build/.
FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
# The upgrade brings in fixes that the base image does not have yet.
# The font cache is filled here because no user can write it when the container
# runs. fontconfig compares each font folder's time with the cache down to the
# nanosecond, and a layer keeps whole seconds, so set whole seconds first.
RUN apk --no-cache upgrade \
    && apk --no-cache add ca-certificates graphviz font-liberation \
    && find /usr/share/fonts -type d -exec touch -d @1 {} + \
    && fc-cache -f
COPY LICENSE NOTICE /usr/share/licenses/cartographer/
ARG TARGETPLATFORM
# The mode does not depend on the umask of whoever built the binary.
COPY --chmod=0755 $TARGETPLATFORM/cartographer /usr/local/bin/
WORKDIR /work
USER 65532:65532
ENTRYPOINT ["cartographer"]
