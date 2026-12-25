#!/bin/zsh
# Usage: scripts/ipa.sh [output folder]   (default: build/ipa)
#
# Makes an unsigned Release IPA for a real iPhone, for someone who signs it
# with a developer certificate of their own (ASTRA.md). It needs Xcode 27 and
# no team. Two files come out:
#   Astra-<version>.ipa                 the app with its widgets and share sheet
#   Astra-<version>-no-extensions.ipa   the app alone, for a signing tool or a
#                                       profile that takes one bundle id only
set -e
cd ${0:A:h}/..
OUT=${1:-build/ipa}; mkdir -p $OUT; OUT=${OUT:A}
W=${TMPDIR:-/tmp}/astra-ipa; mkdir -p $W
DD=${ASTRA_DERIVED_DATA:-$W/DerivedData}
rm -rf $W/Astra.xcarchive $W/Payload

xcodegen generate
B=$(date +%Y%m%d%H%M)
xcodebuild archive -project Alma.xcodeproj -scheme Alma -configuration Release -destination 'generic/platform=iOS' \
  -archivePath $W/Astra.xcarchive -derivedDataPath $DD CURRENT_PROJECT_VERSION=$B CODE_SIGNING_ALLOWED=NO \
  -skipPackagePluginValidation -skipMacroValidation > $W/archive.log 2>&1 \
  || { grep -m8 'error:' $W/archive.log; echo "log: $W/archive.log"; exit 1; }

mkdir $W/Payload
ditto $W/Astra.xcarchive/Products/Applications/Alma.app $W/Payload/Alma.app
V=$(plutil -extract CFBundleShortVersionString raw $W/Payload/Alma.app/Info.plist)-$B
pack() { rm -f $1; (cd $W && zip -qry -X $1 Payload); echo $1; }
pack $OUT/Astra-$V.ipa
rm -rf $W/Payload/Alma.app/PlugIns
pack $OUT/Astra-$V-no-extensions.ipa
rm -rf $W/Payload
