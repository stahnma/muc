{
  description = "My Update Center (muc) - fleet update dashboard: muc-server and muc-client";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      lib = nixpkgs.lib;

      # Match the platforms goreleaser ships: server is Linux-only, client also
      # runs on Apple Silicon macOS.
      systems = [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ];
      forAllSystems = f: lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});

      version = "0.4.0-${self.shortRev or self.dirtyShortRev or "dev"}";

      mkPackages = pkgs: {
        muc-server = pkgs.callPackage ./nix/muc-server.nix { inherit version; };
        muc-client = pkgs.callPackage ./nix/muc-client.nix { inherit version; };
      };
    in
    {
      packages = forAllSystems (pkgs:
        let p = mkPackages pkgs;
        in (if pkgs.stdenv.hostPlatform.isLinux then p else { inherit (p) muc-client; }) // {
          default = p.muc-client;
        });

      overlays.default = final: _prev: mkPackages final;

      nixosModules = {
        muc-server = import ./nix/module-server.nix self;
        muc-client = import ./nix/module-client.nix self;
        default = { imports = [ self.nixosModules.muc-server self.nixosModules.muc-client ]; };
      };

      checks = lib.genAttrs [ "x86_64-linux" "aarch64-linux" ] (system:
        let pkgs = nixpkgs.legacyPackages.${system};
        in self.packages.${system} // {
          vm-test = import ./nix/test.nix self { inherit pkgs; };
        });

      formatter = forAllSystems (pkgs: pkgs.nixpkgs-fmt);
    };
}
