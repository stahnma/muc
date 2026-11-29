self:
{ config, lib, pkgs, ... }:

let
  cfg = config.services.muc-server;
  yaml = pkgs.formats.yaml { };
in
{
  options.services.muc-server = {
    enable = lib.mkEnableOption "the My Update Center (muc) server and dashboard";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.muc-server;
      defaultText = lib.literalExpression "muc.packages.\${system}.muc-server";
      description = "The muc-server package to run.";
    };

    settings = lib.mkOption {
      type = yaml.type;
      default = { };
      example = {
        http_port = 8080;
        nats_port = 4222;
        remote_updates = true;
      };
      description = ''
        Written to /etc/muc/config.yml. See server/dist/config.yml in the muc
        repository for the available keys. MUC_* environment variables override
        these.
      '';
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open the dashboard HTTP port and the embedded NATS port.";
    };
  };

  config = lib.mkIf cfg.enable {
    services.muc-server.settings = {
      nats_url = lib.mkDefault "embedded";
      nats_port = lib.mkDefault 4222;
      db_path = lib.mkDefault "/var/lib/muc/systems.db";
      http_port = lib.mkDefault 8080;
    };

    environment.etc."muc/config.yml".source = yaml.generate "muc-config.yml" cfg.settings;

    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall (
      [ (lib.toInt (toString cfg.settings.http_port)) ]
      ++ lib.optional (cfg.settings.nats_url == "embedded") (lib.toInt (toString cfg.settings.nats_port))
    );

    systemd.services.muc-server = {
      description = "My Update Center Server";
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      wantedBy = [ "multi-user.target" ];
      restartTriggers = [ config.environment.etc."muc/config.yml".source ];
      serviceConfig = {
        Type = "simple";
        ExecStart = lib.getExe cfg.package;
        Restart = "on-failure";
        RestartSec = 5;
        DynamicUser = true;
        User = "muc";
        Group = "muc";
        StateDirectory = "muc";
        WorkingDirectory = "/var/lib/muc";
        ProtectSystem = "strict";
        ProtectHome = true;
        NoNewPrivileges = true;
        PrivateTmp = true;
      };
    };
  };
}
