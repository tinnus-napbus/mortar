#!/bin/sh
set -eu

repository="tinnus-napbus/mortar"
install_dir="${MORTAR_INSTALL_DIR:-${HOME:?HOME is not set}/.local/bin}"

fail() {
    printf 'mortar installer: %s\n' "$*" >&2
    exit 1
}

command -v curl >/dev/null 2>&1 || fail "curl is required"

case "$(uname -s)" in
    Linux) os="linux" ;;
    Darwin) os="darwin" ;;
    *) fail "unsupported operating system: $(uname -s)" ;;
esac

case "$(uname -m)" in
    x86_64|amd64) arch="amd64" ;;
    arm64|aarch64) arch="arm64" ;;
    *) fail "unsupported architecture: $(uname -m)" ;;
esac

asset="mortar-${os}-${arch}"
release_url="https://github.com/${repository}/releases/latest/download"
tmp_dir="$(mktemp -d 2>/dev/null || mktemp -d -t mortar-install)"
staged=""

cleanup() {
    if [ -n "${staged}" ]; then
        rm -f "${staged}"
    fi
    rm -rf "${tmp_dir}"
}
trap cleanup EXIT HUP INT TERM

printf 'Downloading latest Mortar release for %s/%s...\n' "${os}" "${arch}"
curl -fsSL --retry 3 -o "${tmp_dir}/${asset}" "${release_url}/${asset}" \
    || fail "could not download ${asset} from the latest GitHub release"
curl -fsSL --retry 3 -o "${tmp_dir}/${asset}.sha256" "${release_url}/${asset}.sha256" \
    || fail "could not download the SHA-256 checksum for ${asset}"

if command -v sha256sum >/dev/null 2>&1; then
    (cd "${tmp_dir}" && sha256sum -c "${asset}.sha256") \
        || fail "SHA-256 verification failed"
elif command -v shasum >/dev/null 2>&1; then
    (cd "${tmp_dir}" && shasum -a 256 -c "${asset}.sha256") \
        || fail "SHA-256 verification failed"
else
    fail "sha256sum or shasum is required to verify the download"
fi

mkdir -p "${install_dir}" || fail "could not create install directory ${install_dir}"
staged="${install_dir}/.mortar-install-$$"
install -m 0755 "${tmp_dir}/${asset}" "${staged}" \
    || fail "could not stage Mortar in ${install_dir}"
mv -f "${staged}" "${install_dir}/mortar" \
    || fail "could not install Mortar at ${install_dir}/mortar"
staged=""

printf 'Installed Mortar at %s/mortar\n' "${install_dir}"
case ":${PATH}:" in
    *:"${install_dir}":*) ;;
    *)
        printf '%s\n' "Add ${install_dir} to PATH, for example:"
        printf '  export PATH="%s:$PATH"\n' "${install_dir}"
        ;;
esac
