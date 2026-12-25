#!/bin/sh
# Builds what a release holds for Windows or Linux into dist/. It runs on Ubuntu, in the checkout of a CI job: the
# version goes into tracked files.
set -eu
system=$1 version=$2

sed -i "/CFBundleShortVersionString/{n;s/>[^<]*</>$version</}" build/darwin/Info.plist
sed -i "s/\"\(file_version\|ProductVersion\)\": \"[^\"]*\"/\"\1\": \"$version\"/" build/windows/info.json
wails3 task build "GOOS=$system"
mkdir -p dist

case $system in
windows)
	cd build/windows/nsis
	wails3 generate webview2bootstrapper -dir .
	makensis -V2 "-DINFO_PRODUCTVERSION=$version" -DARG_WAILS_AMD64_BINARY=../../../bin/gitika.exe project.nsi
	cd ../../..
	mv bin/Gitika-Setup.exe dist/
	zip -jq "dist/Gitika-$version-windows-x64.zip" bin/gitika.exe
	;;
linux)
	export VERSION="$version"
	for format in deb rpm; do
		wails3 tool package -name gitika -format "$format" -config build/linux/nfpm/nfpm.yaml -out bin
	done
	mv bin/gitika.deb "dist/gitika_${version}_amd64.deb"
	mv bin/gitika.rpm "dist/gitika-$version-1.x86_64.rpm"
	;;
esac
