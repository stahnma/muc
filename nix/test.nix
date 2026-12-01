# NixOS VM test: a server and a client on separate machines. The client
# points at the server's embedded NATS and must show up on the dashboard API.
self:
{ pkgs, ... }:

pkgs.testers.runNixOSTest {
  name = "muc";

  nodes = {
    server = {
      imports = [ self.nixosModules.muc-server ];
      services.muc-server = {
        enable = true;
        openFirewall = true;
        settings.consul_url = "";
      };
      environment.systemPackages = [ pkgs.curl ];
    };

    client = {
      imports = [ self.nixosModules.muc-client ];
      services.muc-client = {
        enable = true;
        settings.nats_url = "nats://server:4222";
      };
    };
  };

  testScript = ''
    start_all()
    server.wait_for_unit("muc-server.service")
    server.wait_for_open_port(8080)
    server.wait_for_open_port(4222)
    client.wait_for_unit("muc-client.service")
    server.wait_until_succeeds("curl -sf http://localhost:8080/api/systems | grep -q client")
  '';
}
