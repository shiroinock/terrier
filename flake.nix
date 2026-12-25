{
  description = "terrier — 資料の置き場(Markdown + iCloud)の CLI";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      version = "0.1.0";
      systems = [
        "aarch64-darwin"
        "x86_64-linux"
        "aarch64-linux"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (pkgs: rec {
        terrier = pkgs.buildGoModule {
          pname = "terrier";
          inherit version;
          src = pkgs.lib.fileset.toSource {
            root = ./.;
            fileset = pkgs.lib.fileset.unions [
              ./cli
              ./schema
            ];
          };
          modRoot = "cli";
          vendorHash = "sha256-RUkNlwTA34e0kdv3vRbjqPamZH359I1mz1/DDFBpYX4=";
          env.CGO_ENABLED = "0"; # modernc.org/sqlite は純 Go
          nativeBuildInputs = [ pkgs.makeWrapper ];
          # 実行時に呼ぶ外部コマンドは暗黙にシステムへ頼らず、wrapper で PATH に足す
          postInstall = ''
            wrapProgram $out/bin/terrier --prefix PATH : ${pkgs.lib.makeBinPath [ pkgs.yt-dlp ]}
          '';
          ldflags = [
            "-s"
            "-w"
            "-X main.version=${version}"
          ];
          meta = {
            description = "terrier: 資料の置き場(Markdown + iCloud)の CLI";
            mainProgram = "terrier";
          };
        };
        default = terrier;
      });

      # nix-darwin のモジュールを(読み込みはせず)評価して、出る launchd の設定が Go の plist と合うかを見る
      checks = forAllSystems (
        pkgs:
        let
          lib = pkgs.lib;
          terrier = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
          evalWith =
            terrierConfig:
            (lib.evalModules {
              specialArgs = { inherit pkgs; };
              modules = [
                self.darwinModules.default
                {
                  options.launchd.user.agents = lib.mkOption {
                    type = lib.types.attrsOf lib.types.attrs;
                    default = { };
                  };
                  config.services.terrier = {
                    root = "/Users/me/Documents";
                    logFile = "/Users/me/Library/Logs/terrier/ingest.log";
                  }
                  // terrierConfig;
                }
              ];
            }).config.launchd.user.agents;
          on = evalWith {
            enable = true;
            x = {
              enable = true;
              logFile = "/Users/me/Library/Logs/terrier/x-sync.log";
            };
          };
          off = evalWith { enable = true; };
          sc = on.terrier-x.serviceConfig;
          hours = map (d: d.Hour) sc.StartCalendarInterval;
        in
        {
          darwin-module =
            assert on ? terrier-ingest;
            assert !(off ? terrier-x);
            assert sc.Label == "dev.shiroinock.terrier.x-sync";
            assert
              sc.ProgramArguments == [
                "${terrier}/bin/terrier"
                "x"
                "sync"
              ];
            assert lib.all (d: d.Minute == 20) sc.StartCalendarInterval;
            assert sc.StandardOutPath == "/Users/me/Library/Logs/terrier/x-sync.log";
            pkgs.runCommand "terrier-darwin-module-check" { } ''
              plist=$(${terrier}/bin/terrier launchd plist --job x-sync --bin ${terrier}/bin/terrier --log /l/x-sync.log --root /r)
              echo "$plist" | grep -q '<string>${sc.Label}</string>'
              for h in ${lib.concatMapStringsSep " " toString hours}; do
                echo "$plist" | grep -q "<integer>$h</integer>"
              done
              [ "$(echo "$plist" | grep -c '<key>Hour</key>')" = ${toString (builtins.length hours)} ]
              touch $out
            '';
        }
      );

      apps = forAllSystems (pkgs: {
        default = {
          type = "app";
          program = "${self.packages.${pkgs.stdenv.hostPlatform.system}.default}/bin/terrier";
          meta.description = "terrier の CLI";
        };
      });

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages =
            with pkgs;
            [
              go
              gopls
              sqlite
              yt-dlp
              # ログ・トレースを手元で見る(README の「ログ」)。OTLP/HTTP を localhost:4318 で受ける
              otel-desktop-viewer
            ]
            # アプリ(apple/)の Xcode プロジェクトを project.yml から作る。Xcode 自体は Nix の外
            ++ lib.optionals stdenv.hostPlatform.isDarwin [ xcodegen ];
        };
      });

      # nix-darwin: services.terrier.enable = true; で launchd の ingest を入れる
      darwinModules.default =
        {
          config,
          lib,
          pkgs,
          ...
        }:
        let
          cfg = config.services.terrier;
        in
        {
          options.services.terrier = {
            enable = lib.mkEnableOption "terrier の ingest(launchd の user agent)";
            package = lib.mkOption {
              type = lib.types.package;
              default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
              description = "terrier のパッケージ。";
            };
            root = lib.mkOption {
              type = lib.types.str;
              example = "/Users/me/Library/Mobile Documents/iCloud~dev~shiroinock~terrier/Documents";
              description = "置き場(iCloud コンテナの Documents)の絶対パス。";
            };
            logFile = lib.mkOption {
              type = lib.types.str;
              example = "/Users/me/Library/Logs/terrier/ingest.log";
              description = "ログのファイル(iCloud の外)の絶対パス。";
            };
            interval = lib.mkOption {
              type = lib.types.int;
              default = 300;
              description = "StartInterval(秒)。";
            };
            summarize = {
              enable = lib.mkEnableOption "terrier summarize(X の投稿の要約の下書きを、毎時 40 分に claude で作る launchd の user agent)";
              logFile = lib.mkOption {
                type = lib.types.str;
                example = "/Users/me/Library/Logs/terrier/summarize.log";
                description = "summarize のログのファイル(iCloud の外)の絶対パス。";
              };
              claude = lib.mkOption {
                type = lib.types.nullOr lib.types.str;
                default = null;
                example = "/Users/me/.local/bin/claude";
                description = "claude の絶対パス($TERRIER_CLAUDE に入る)。null なら agent の PATH から探す。claude は Nix の依存にしない(認証が使う人のもの)。";
              };
            };
            x = {
              enable = lib.mkEnableOption "terrier x sync(X のブックマークを 6 時間ごと(3:20・9:20・15:20・21:20)に取る launchd の user agent。先に `terrier x login` を手で流しておく)";
              logFile = lib.mkOption {
                type = lib.types.str;
                example = "/Users/me/Library/Logs/terrier/x-sync.log";
                description = "x sync のログのファイル(iCloud の外)の絶対パス。";
              };
            };
          };
          config = lib.mkIf cfg.enable {
            launchd.user.agents.terrier-ingest.serviceConfig = {
              Label = "dev.shiroinock.terrier.ingest";
              ProgramArguments = [
                "${cfg.package}/bin/terrier"
                "ingest"
              ];
              EnvironmentVariables.TERRIER_ROOT = cfg.root;
              StartInterval = cfg.interval;
              WatchPaths = [ "${cfg.root}/inbox" ];
              ThrottleInterval = 30;
              ProcessType = "Background";
              StandardOutPath = cfg.logFile;
              StandardErrorPath = cfg.logFile;
            };
            launchd.user.agents.terrier-summarize = lib.mkIf cfg.summarize.enable {
              serviceConfig = {
                Label = "dev.shiroinock.terrier.summarize";
                ProgramArguments = [
                  "${cfg.package}/bin/terrier"
                  "summarize"
                ];
                EnvironmentVariables = {
                  TERRIER_ROOT = cfg.root;
                }
                // lib.optionalAttrs (cfg.summarize.claude != null) { TERRIER_CLAUDE = cfg.summarize.claude; };
                StartCalendarInterval = [ { Minute = 40; } ];
                ThrottleInterval = 30;
                ProcessType = "Background";
                StandardOutPath = cfg.summarize.logFile;
                StandardErrorPath = cfg.summarize.logFile;
              };
            };
            launchd.user.agents.terrier-x = lib.mkIf cfg.x.enable {
              serviceConfig = {
                Label = "dev.shiroinock.terrier.x-sync";
                ProgramArguments = [
                  "${cfg.package}/bin/terrier"
                  "x"
                  "sync"
                ];
                EnvironmentVariables.TERRIER_ROOT = cfg.root;
                StartCalendarInterval =
                  map
                    (hour: {
                      Hour = hour;
                      Minute = 20;
                    })
                    [
                      3
                      9
                      15
                      21
                    ];
                ThrottleInterval = 30;
                ProcessType = "Background";
                StandardOutPath = cfg.x.logFile;
                StandardErrorPath = cfg.x.logFile;
              };
            };
          };
        };

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
