# Unpublished Homebrew source formula candidate for beehive v1.0.0.
#
# Context: this supersedes Homebrew/homebrew-core#297372, the node-based
# formula for the TypeScript product. The Go build uses a
# source tarball (beehive-<version>-src.tar.gz: the git tree at the tag
# plus the bundled catalog assets at the archive root — see
# scripts/release/assemble_source.py). The current tag release workflow
# does not assemble or publish that archive. This formula builds it with Go.
# The cask sketch next door (packaging/homebrew/Casks/beehive.rb) is
# the vendor-tap alternative (prebuilt binaries) and stays untouched.
#
# Submission note: the sha256 below is a placeholder. A source archive
# would need to be assembled and published before this formula can be used.
class Beehive < Formula
  desc "Coding agent harness with a persistent Python control environment"
  homepage "https://github.com/csmoke66/beehive"
  url "https://github.com/csmoke66/beehive/releases/download/v1.0.0/beehive-1.0.0-src.tar.gz"
  # TODO: replace with the v1.0.0 src-tarball sha256 from the release SHA256SUMS
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  license "MIT"

  livecheck do
    url "https://github.com/csmoke66/beehive/releases/latest"
    # Match stable source archive names only.
    regex(/beehive-v?(\d+(?:\.\d+)+)-src\.tar\.gz/i)
  end

  depends_on "go" => :build
  # The binary bootstraps its kernel venv through uv whenever one must be
  # created or refreshed, so it is a hard runtime dependency.
  depends_on "uv"

  def install
    ENV["GOFLAGS"] = "-mod=mod"
    system "go", "build", "-trimpath", "-ldflags",
      "-X github.com/csmoke66/beehive/internal/cli.Version=#{version}",
      "-o", "beehive", "./cmd/beehive"
    # The shipped payload set (assemble_artifacts.py STAGED_ENTRIES): the
    # binary plus the kernel runtime, skills, and the bundled catalog
    # assets it resolves beside its executable.
    libexec.install "beehive"
    libexec.install "beehive-runtime", "skills", "workflows", "plugins"
    libexec.install "models.bundled.json", "mcp-services.bundled.json"
    libexec.install "LICENSE", "README.md", "licenses"
    bin.install_symlink libexec/"beehive"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/beehive --version")
  end
end
