{ lib, buildGoModule, version }:

buildGoModule {
  pname = "muc-client";
  inherit version;

  src = lib.cleanSource ../client;
  vendorHash = "sha256-DIF77D3ZbyR4t7AtZrRybCnm/vHJ/1FZbp0brPuwWVw=";

  env.CGO_ENABLED = 0;
  ldflags = [ "-s" "-w" "-X main.Version=${version}" ];

  subPackages = [ "." ];

  postInstall = ''
    mv $out/bin/client $out/bin/muc-client
    install -Dm755 scripts/upd $out/libexec/muc/upd
  '';

  meta = {
    description = "My Update Center - client agent";
    homepage = "https://github.com/stahnma/muc";
    license = lib.licenses.mit;
    mainProgram = "muc-client";
    platforms = lib.platforms.linux ++ lib.platforms.darwin;
  };
}
