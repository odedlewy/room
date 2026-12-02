#!/bin/sh
# בונה את snaaap.exe לווינדוס. דורש Go ו-npm.
# הסמל של הקובץ נמצא ב-rsrc_windows_amd64.syso (נוצר בעזרת go-winres מתוך snaaap.ico).
# אוסף לתוך web/ את הדף, הסמלים, הספריות והגופן, ומטמיע אותם בקובץ ההפעלה.
set -e
cd "$(dirname "$0")"
rm -rf web && mkdir -p web/lib
cp ../index.html ../favicon-64.png ../apple-touch-icon.png ../icon-192.png web/
T=$(mktemp -d)
( cd "$T" && npm pack --silent xlsx@0.18.5 jszip@3.10.1 qrcode-generator@2.0.4 @ably/pubsub-device@3.2.0 @fontsource/rubik@5 >/dev/null && for f in *.tgz; do mkdir -p "${f%.tgz}" && tar xzf "$f" -C "${f%.tgz}"; done )
cp "$T"/xlsx-*/package/dist/xlsx.full.min.js web/lib/
cp "$T"/jszip-*/package/dist/jszip.min.js web/lib/
cp "$T"/qrcode-generator-*/package/dist/qrcode.js web/lib/
cp "$T"/ably-pubsub-device-*/package/dist/cdn/ably.min.js web/lib/
CSS=web/lib/rubik.css; : > $CSS
for w in 400 500 700 800 900; do
  for s in hebrew latin; do
    cp "$T"/fontsource-rubik-*/package/files/rubik-$s-$w-normal.woff2 web/lib/
    case $s in hebrew) R='U+0307-0308,U+0590-05FF,U+200C-2010,U+20AA,U+25CC,U+FB1D-FB4F';; latin) R='U+0000-00FF,U+0131,U+0152-0153,U+02BB-02BC,U+02C6,U+02DA,U+02DC,U+0304,U+0308,U+0329,U+2000-206F,U+20AC,U+2122,U+2191,U+2193,U+2212,U+2215,U+FEFF,U+FFFD';; esac
    echo "@font-face{font-family:'Rubik';font-style:normal;font-display:swap;font-weight:$w;src:url(rubik-$s-$w-normal.woff2) format('woff2');unicode-range:$R}" >> $CSS
  done
done
rm -rf "$T"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o "dist/snaaap.exe" .
ls -la dist
