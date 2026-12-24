#!/usr/bin/env bash
# Makes the icon of the Mac app from icon.svg. Needs a Mac.
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/icon.iconset"
cat > "$work/draw.js" <<'JS'
ObjC.import('AppKit')
function run([from, to, size]) {
  size = +size
  const picture = $.NSImage.alloc.initWithContentsOfFile(from)
  const bits = $.NSBitmapImageRep.alloc.initWithBitmapDataPlanesPixelsWidePixelsHighBitsPerSampleSamplesPerPixelHasAlphaIsPlanarColorSpaceNameBytesPerRowBitsPerPixel(null, size, size, 8, 4, true, false, $.NSDeviceRGBColorSpace, 0, 0)
  $.NSGraphicsContext.setCurrentContext($.NSGraphicsContext.graphicsContextWithBitmapImageRep(bits))
  picture.drawInRect($.NSMakeRect(0, 0, size, size))
  bits.representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $()).writeToFileAtomically(to, true)
}
JS
for s in 16 32 128 256 512; do
  osascript -l JavaScript "$work/draw.js" "$PWD/icon.svg" "$work/icon.iconset/icon_${s}x${s}.png" "$s"
  [ "$s" = 512 ] && continue # 1024 pixels would double the size of the file, and only a full-screen preview shows them
  osascript -l JavaScript "$work/draw.js" "$PWD/icon.svg" "$work/icon.iconset/icon_${s}x${s}@2x.png" "$((s * 2))"
done
iconutil -c icns -o icon.icns "$work/icon.iconset"
ls -l icon.icns
