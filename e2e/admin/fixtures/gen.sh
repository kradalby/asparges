#!/usr/bin/env bash
# Makes the photos the admin's tests upload: synthetic, so nobody is in them.
# The shapes show how a picture is turned and cropped. Needs ImageMagick 7.
set -euo pipefail
cd "$(dirname "$0")"

photo() { # name, width, height, sky, ground, sun
  magick -size "$2x$3" "gradient:$4-$5" \
    -fill "$6" -draw "circle $(($2 * 2 / 3)),$(($3 / 3)) $(($2 * 2 / 3 + $2 / 8)),$(($3 / 3))" \
    -fill '#4a5348' -draw "polygon 0,$3 0,$(($3 * 3 / 4)) $(($2 / 3)),$(($3 / 2)) $2,$(($3 * 4 / 5)) $2,$3" \
    -quality 85 -strip "$1.jpg"
}
photo landskap 1300 1084 '#b9d3e6' '#f3e3c3' '#fff6d0'
photo portrett 900 1134 '#d9c6b3' '#83685a' '#9f3a35'
photo hage 1000 1260 '#cfe3c4' '#6f8f5c' '#c85a9b'
photo konsert 1000 1219 '#2c2a40' '#8a4f3d' '#f0c060'
