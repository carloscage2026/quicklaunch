#!/bin/sh
# macos-selfsigned-cert.sh makes the self-signed certificate that signs
# Quicklaunch's macOS builds, valid for code signing for 10 years, and
# checks that codesign signs with it. See docs/signing.md.
#
#   scripts/macos-selfsigned-cert.sh [-name "Quicklaunch Self-Signed"] [-o dir]
#
# It writes <dir>/quicklaunch-signing.p12, the certificate with its private
# key, protected by the password in P12_PASSWORD, or by a random one it
# prints. Keep the file and its password in a password manager, and give
# them to CI as the secrets it prints: macOS knows the app by its
# certificate, so builds signed with another one are another app, which
# users allow anew.
#
# The check imports the certificate into a keychain of its own, in a
# temporary folder, which codesign finds while it is in the user's keychain
# search list; the list is put back as the script ends.
set -eu

name="Quicklaunch Self-Signed"
out="."
while [ $# -gt 0 ]; do
	case "$1" in
	-name) name="$2"; shift 2 ;;
	-o) out="$2"; shift 2 ;;
	*) echo "usage: $0 [-name identity] [-o dir]" >&2; exit 2 ;;
	esac
done

p12="$out/quicklaunch-signing.p12"
if [ -e "$p12" ]; then
	echo "$p12 exists: a new certificate would make the app another app to macOS." >&2
	exit 1
fi
mkdir -p "$out"

tmp="$(mktemp -d)"
keychain="$tmp/check.keychain-db"
# The user's keychain search list, one path a line.
searchList="$(security list-keychains -d user | sed -e 's/^[[:space:]]*"//' -e 's/"[[:space:]]*$//')"

# setSearchList sets the user's keychain search list to the keychains it is
# given, then those of the list the user had.
setSearchList() {
	while IFS= read -r k; do
		if [ -n "$k" ]; then set -- "$@" "$k"; fi
	done <<EOF
$searchList
EOF
	security list-keychains -d user -s "$@"
}

cleanup() {
	setSearchList
	security delete-keychain "$keychain" 2>/dev/null || true
	rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 1' INT TERM

cat > "$tmp/cert.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $name
[ext]
basicConstraints = critical, CA:false
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
subjectKeyIdentifier = hash
EOF
openssl req -x509 -newkey rsa:2048 -sha256 -days 3650 -nodes -config "$tmp/cert.cnf" \
	-keyout "$tmp/key.pem" -out "$tmp/cert.pem" 2>/dev/null

generated=""
if [ -z "${P12_PASSWORD:-}" ]; then
	P12_PASSWORD="$(openssl rand -base64 24)"
	generated=1
fi
export P12_PASSWORD
# 3DES and SHA-1, which security import reads on every macOS the app runs
# on; OpenSSL 3 writes AES by default, which macOS 12 cannot import.
openssl pkcs12 -export -inkey "$tmp/key.pem" -in "$tmp/cert.pem" -name "$name" -out "$p12" \
	-passout env:P12_PASSWORD -keypbe PBE-SHA1-3DES -certpbe PBE-SHA1-3DES -macalg sha1
chmod 600 "$p12"

# The check: sign a script with the certificate from a keychain of its
# own, as the release workflow signs the app.
keychainPassword="$(openssl rand -base64 24)"
security create-keychain -p "$keychainPassword" "$keychain"
security unlock-keychain -p "$keychainPassword" "$keychain"
security import "$p12" -k "$keychain" -P "$P12_PASSWORD" -T /usr/bin/codesign >/dev/null
security set-key-partition-list -S apple-tool:,apple: -s -k "$keychainPassword" "$keychain" >/dev/null
setSearchList "$keychain"
printf '#!/bin/sh\n' > "$tmp/check"
codesign --force --sign "$name" --keychain "$keychain" "$tmp/check"
codesign --verify --strict "$tmp/check"
requirement="$(codesign -d -r - "$tmp/check" 2>&1 | sed -n 's/^designated => //p')"
sha1="$(openssl x509 -in "$tmp/cert.pem" -noout -fingerprint -sha1 | sed 's/.*=//; s/://g')"

cat <<EOF
Wrote $p12: the certificate "$name", valid until $(openssl x509 -in "$tmp/cert.pem" -noout -enddate | sed 's/notAfter=//').
SHA-1 $sha1. codesign signed with it, and the code it signs is known by:
  $requirement
EOF
if [ -n "$generated" ]; then
	echo "Its password: $P12_PASSWORD"
fi
cat <<EOF

Keep the file and its password in your password manager. Then give them to the release
workflow:

  base64 -i "$p12" | gh secret set MACOS_CERTIFICATE
  gh secret set MACOS_CERTIFICATE_PASSWORD
  gh secret set MACOS_SIGNING_IDENTITY --body "$name"
EOF
