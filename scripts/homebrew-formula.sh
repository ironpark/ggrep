#!/bin/sh
# Generate a Homebrew Formula/ggrep.rb from a release tag and its checksums.txt.
#
# Usage:
#   scripts/homebrew-formula.sh v0.5.0 dist/checksums.txt > Formula/ggrep.rb

set -eu

if [ "$#" -ne 2 ]; then
    echo "usage: $0 <tag> <checksums.txt>" >&2
    exit 1
fi

TAG="$1"
CHECKSUMS="$2"
VERSION="${TAG#v}"

[ -f "$CHECKSUMS" ] || { echo "error: checksums file not found: $CHECKSUMS" >&2; exit 1; }

sha_for() {
    name="ggrep_${TAG}_${1}.tar.gz"
    sha="$(awk -v target="$name" '$2 == target || $2 == "*" target {print $1; exit}' "$CHECKSUMS")"
    if [ -z "$sha" ]; then
        echo "error: checksum for ${name} not found in ${CHECKSUMS}" >&2
        exit 1
    fi
    printf '%s' "$sha"
}

SHA_DARWIN_ARM64="$(sha_for darwin_arm64)"
SHA_DARWIN_AMD64="$(sha_for darwin_amd64)"
SHA_LINUX_ARM64="$(sha_for linux_arm64)"
SHA_LINUX_AMD64="$(sha_for linux_amd64)"

cat <<EOF
# typed: false
# frozen_string_literal: true

# Written by the release workflow of github.com/ironpark/ggrep; edits made
# here are overwritten by the next release.
class Ggrep < Formula
  desc "Fast, SIMD-accelerated drop-in replacement for ripgrep (gg CLI)"
  homepage "https://github.com/ironpark/ggrep"
  version "${VERSION}"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/ironpark/ggrep/releases/download/${TAG}/ggrep_${TAG}_darwin_arm64.tar.gz"
      sha256 "${SHA_DARWIN_ARM64}"
    end
    on_intel do
      url "https://github.com/ironpark/ggrep/releases/download/${TAG}/ggrep_${TAG}_darwin_amd64.tar.gz"
      sha256 "${SHA_DARWIN_AMD64}"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/ironpark/ggrep/releases/download/${TAG}/ggrep_${TAG}_linux_arm64.tar.gz"
      sha256 "${SHA_LINUX_ARM64}"
    end
    on_intel do
      url "https://github.com/ironpark/ggrep/releases/download/${TAG}/ggrep_${TAG}_linux_amd64.tar.gz"
      sha256 "${SHA_LINUX_AMD64}"
    end
  end

  def install
    bin.install "gg"
    (man1/"gg.1").write Utils.safe_popen_read(bin/"gg", "--generate", "man")
    (bash_completion/"gg").write Utils.safe_popen_read(bin/"gg", "--generate", "complete-bash")
    (zsh_completion/"_gg").write Utils.safe_popen_read(bin/"gg", "--generate", "complete-zsh")
    (fish_completion/"gg.fish").write Utils.safe_popen_read(bin/"gg", "--generate", "complete-fish")
  end

  def caveats
    <<~EOS
      The CLI binary is installed as \`gg\`.
      To safely link \`rg\` -> \`gg\` in ~/.local/bin (survives \`brew upgrade\`):
        gg --link-rg
      (Also supports --link-fd, --link-grep, --link-find, --link-all, --link-status, --unlink-all.)
    EOS
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/gg --version")
    (testpath/"sample.txt").write("hello ggrep\\nworld\\n")
    assert_equal "1:hello ggrep\\n", shell_output("#{bin}/gg -n ggrep sample.txt")
  end
end
EOF
