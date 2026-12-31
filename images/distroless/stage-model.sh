#!/bin/sh
# Stages into $1 exactly what the model image loads, for a FROM-scratch
# image (images/Dockerfile.model).
#
# cmd/model is a purego binary, so it brings the dynamic linker and libc.
# What it loads it dlopens, so nothing names it in a DT_NEEDED: llama.cpp's
# libraries in /usr/lib/llama (libllama, libggml, libggml-base and the
# backends ggml finds beside them: a CPU build per instruction set, and
# CUDA where the image has it) and libffi, through which yzma calls them.
# lddtree follows each one's own DT_NEEDED tree: libstdc++, libgomp, libm,
# and for the CUDA backend the CUDA runtime, which is staged beside it.
# libcuda.so.1 is the driver's and comes from the node (the NVIDIA runtime
# class mounts it), so it is the one name left unresolved.
set -eu
dst=$1
multiarch=$(gcc -print-multiarch 2>/dev/null || dpkg-architecture -qDEB_HOST_MULTIARCH)
sys=/usr/lib/$multiarch

mkdir -p "$dst/usr/lib/llama" "$dst/usr/lib64" "$dst/usr/bin"
ln -sfn usr/lib "$dst/lib"
ln -sfn usr/lib64 "$dst/lib64"

export LD_LIBRARY_PATH=/usr/lib/llama
trace() {
	for f in "$@"; do
		[ -e "$f" ] || { echo "stage-model.sh: $f does not exist" >&2; exit 1; }
		lddtree --copy-to-tree "$dst" "$f" >/dev/null
	done
}
trace /usr/bin/model "$sys"/libffi.so.8
for f in /usr/lib/llama/*.so*; do
	if [ -L "$f" ]; then
		cp -a "$f" "$dst/usr/lib/llama/"
	else
		trace "$f"
	fi
done
# lddtree copies a file under the name it was asked for, so libffi is staged
# as its soname, the name the loader is asked for. Prove it resolves: a link
# copied over it here once left the image with a name and no file.
[ -f "$dst$sys/libffi.so.8" ] && [ ! -L "$dst$sys/libffi.so.8" ] || {
	echo "stage-model.sh: libffi.so.8 was not staged as a file" >&2
	exit 1
}

# Notices: the copyright file of every Debian package a staged file came
# from, and the licences the build stages put in /usr/share/licenses
# (llama.cpp, yzma, the Jinja engine, clustarr, and NVIDIA's for the CUDA
# runtime where the image has it).
find "$dst" -type f | while read -r f; do
	p=${f#"$dst"}
	pkg=$(dpkg -S "$p" 2>/dev/null || dpkg -S "/usr${p#/usr}" 2>/dev/null || dpkg -S "${p#/usr}" 2>/dev/null || true)
	pkg=${pkg%%:*}
	pkg=${pkg%%,*}
	[ -n "$pkg" ] && [ -f "/usr/share/doc/$pkg/copyright" ] || continue
	mkdir -p "$dst/usr/share/doc/$pkg"
	cp "/usr/share/doc/$pkg/copyright" "$dst/usr/share/doc/$pkg/copyright"
done
mkdir -p "$dst/usr/share"
cp -r /usr/share/licenses "$dst/usr/share/"

mkdir -p "$dst/etc/ssl/certs" "$dst/models" "$dst/tmp"
cp /etc/ssl/certs/ca-certificates.crt "$dst/etc/ssl/certs/"
printf 'root:x:0:0:root:/root:/sbin/nologin\nclustarr:x:1000:1000::/nonexistent:/sbin/nologin\n' >"$dst/etc/passwd"
printf 'root:x:0:\nclustarr:x:1000:\n' >"$dst/etc/group"
chown 1000:1000 "$dst/models"
chmod 1777 "$dst/tmp"

# The image runs one program. llama.cpp's release carries its own server
# and tools beside the libraries; none of them is this image's.
for f in "$dst"/usr/lib/llama/*; do
	case "$(basename "$f")" in
		*.so|*.so.*) ;;
		*) echo "stage-model.sh: $f is not a library" >&2; exit 1 ;;
	esac
done
