{ lib, buildGoModule, version }:

buildGoModule {
  pname = "muc-server";
  inherit version;

  src = lib.cleanSource ../server;
  vendorHash = "sha256-wtxe74a1ByUgsfJ5wxp09ML3RpEUdbUGuGFj72fbXPs=";
  subPackages = [ "." ];

  env.CGO_ENABLED = 0;
  ldflags = [ "-s" "-w" "-X main.Version=${version}" ];

  postInstall = ''
    mv $out/bin/server $out/bin/muc-server
  '';

  meta = {
    description = "My Update Center - server and web dashboard";
    homepage = "https://github.com/stahnma/muc";
    license = lib.licenses.mit;
    mainProgram = "muc-server";
    platforms = lib.platforms.linux;
  };
}
