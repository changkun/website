# Copyright 2020 Changkun Ou. All rights reserved.
# Use of this source code is governed by a MIT
# license that can be found in the LICENSE file.

# The fonts the ideas pipeline renders its drawings with, to check them:
# Droid Sans, Serif and Mono for Latin text, and Droid Sans Fallback for
# Chinese. Only these files are kept; the packages hold many more.
FROM alpine AS fonts
RUN apk add --no-cache font-droid font-droid-nonlatin

FROM alpine
# Publishing calls the model gateway, the GitHub API and OpenAI's Image
# API, and the login fetches latere's keys, all over TLS. resvg renders
# the drawings of the ideas pipeline for the model to check; it comes from
# Alpine's testing repository, and if it cannot be installed the heavier
# rsvg-convert from the stable one takes its place.
RUN apk add --no-cache ca-certificates && \
    (apk add --no-cache --repository=https://dl-cdn.alpinelinux.org/alpine/edge/testing resvg || \
     apk add --no-cache rsvg-convert)
# The blog's audio is encoded to MP3 by lame.
RUN apk add --no-cache lame
COPY --from=fonts \
    /usr/share/fonts/droid/DroidSans.ttf \
    /usr/share/fonts/droid/DroidSans-Bold.ttf \
    /usr/share/fonts/droid/DroidSansMono.ttf \
    /usr/share/fonts/droid/DroidSerif-Regular.ttf \
    /usr/share/fonts/droid/DroidSerif-Bold.ttf \
    /usr/share/fonts/droid/DroidSerif-Italic.ttf \
    /usr/share/fonts/droid-nonlatin/DroidSansFallbackFull.ttf \
    /usr/share/fonts/droid/
COPY website /app/website
EXPOSE 80
CMD ["/app/website"]
