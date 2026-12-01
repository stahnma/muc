self:
{ config, lib, pkgs, ... }:

let
  cfg = config.services.muc-client;
  yaml = pkgs.formats.yaml { };
in
{
  options.services.muc-client = {
    enable = lib.mkEnableOption "the My Update Center (muc) client agent";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.muc-client;
      defaultText = lib.literalExpression "muc.packages.\${system}.muc-client";
      description = "The muc-client package to run.";
    };

    settings = lib.mkOption {
      type = yaml.type;
      default = { };
      example = {
        nats_url = "nats://muc-server.lan:4222";
      };
      description = ''
        Written to /etc/muc/client.yml. See client/dist/client.yml in the muc
        repository for the available keys. Leave empty to use DNS/Consul
        discovery.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    environment.etc."muc/client.yml" = lib.mkIf (cfg.settings != { }) {
      source = yaml.generate "muc-client.yml" cfg.settings;
    };

    systemd.services.muc-client = {
      description = "My Update Center Client";
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      wantedBy = [ "multi-user.target" ];
      restartTriggers = lib.optional (cfg.settings != { }) config.environment.etc."muc/client.yml".source;

      # Update detection on NixOS shells out to nix-channel and
      # `nixos-rebuild dry-run`; reboot detection and remote reboots use
      # systemctl. None of these are on a unit's default PATH.
      path = [
        config.nix.package
        config.system.build.nixos-rebuild
        config.systemd.package
        pkgs.coreutils
      ];

      serviceConfig = {
        Type = "simple";
        # Root for the same reason as on other distros: the package manager
        # needs it to refresh metadata. No StateDirectory; the client writes
        # nothing of its own.
        User = "root";
        Group = "root";
        ExecStart = lib.getExe cfg.package;
        ExecReload = "${pkgs.coreutils}/bin/kill -s USR1 $MAINPID";
        Restart = "always";
        RestartSec = 30;
        KillMode = "process";
        # nixos-rebuild dry-run evaluates the system and may write to
        # /nix/var and /root/.cache, so the filesystem is left writable here.
        NoNewPrivileges = true;
        PrivateTmp = true;
      };
    };
  };
}
