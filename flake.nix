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
          nativeCheckInputs = [ pkgs.poppler-utils ];
          # 実行時に呼ぶ外部コマンドは暗黙にシステムへ頼らず、wrapper で PATH に足す
          postInstall = ''
            wrapProgram $out/bin/terrier --prefix PATH : ${pkgs.lib.makeBinPath [ pkgs.yt-dlp pkgs.poppler-utils ]}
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

      # nix-darwin のモジュールを(読み込みはせず)評価して、出る launchd の設定が Go の plist と合うかを見る。
      # 本物の nix-darwin ではなく、launchd.user.agents だけを持つ代わりの定義で評価するので、見るのはこのモジュールが
      # 決める鍵(TERRIER_ROOT・XDG_*・時刻・引数など)だけ。nix-darwin が足す物(PATH など)は見ない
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
            stateHome = "/Users/me/.local/state";
            cacheHome = "/Users/me/.cache";
            x = {
              enable = true;
              logFile = "/Users/me/Library/Logs/terrier/x-sync.log";
              rescan = {
                enable = true;
                logFile = "/Users/me/Library/Logs/terrier/x-rescan.log";
              };
            };
          };
          off = evalWith { enable = true; };
          sc = on.terrier-x.serviceConfig;
          rc = on.terrier-x-rescan.serviceConfig;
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
            assert
              sc.EnvironmentVariables == {
                TERRIER_ROOT = "/Users/me/Documents";
                XDG_STATE_HOME = "/Users/me/.local/state";
                XDG_CACHE_HOME = "/Users/me/.cache";
              };
            assert !(off.terrier-ingest.serviceConfig.EnvironmentVariables ? XDG_STATE_HOME);
            assert sc.ThrottleInterval == 30 && sc.ProcessType == "Background";
            assert !(off ? terrier-x-rescan);
            assert rc.Label == "dev.shiroinock.terrier.x-rescan";
            assert
              rc.ProgramArguments == [
                "${terrier}/bin/terrier"
                "x"
                "rescan"
              ];
            assert
              rc.StartCalendarInterval == [
                {
                  Hour = 5;
                  Minute = 20;
                }
              ];
            assert rc.StandardOutPath == "/Users/me/Library/Logs/terrier/x-rescan.log";
            assert rc.EnvironmentVariables == sc.EnvironmentVariables;
            assert rc.ThrottleInterval == 30 && rc.ProcessType == "Background";
            pkgs.runCommand "terrier-darwin-module-check" { } ''
              plist=$(${terrier}/bin/terrier launchd plist --job x-sync --bin ${terrier}/bin/terrier --log /l/x-sync.log --root /r \
                --state-home ${sc.EnvironmentVariables.XDG_STATE_HOME} --cache-home ${sc.EnvironmentVariables.XDG_CACHE_HOME})
              echo "$plist" | grep -q '<key>XDG_STATE_HOME</key>'
              echo "$plist" | grep -q '<key>XDG_CACHE_HOME</key>'
              echo "$plist" | grep -q '<integer>${toString sc.ThrottleInterval}</integer>'
              echo "$plist" | grep -q '<string>${sc.ProcessType}</string>'
              echo "$plist" | grep -q '<string>${sc.Label}</string>'
              for h in ${lib.concatMapStringsSep " " toString hours}; do
                echo "$plist" | grep -q "<integer>$h</integer>"
              done
              [ "$(echo "$plist" | grep -c '<key>Hour</key>')" = ${toString (builtins.length hours)} ]
              rplist=$(${terrier}/bin/terrier launchd plist --job x-rescan --bin ${terrier}/bin/terrier --log /l/x-rescan.log --root /r \
                --state-home ${rc.EnvironmentVariables.XDG_STATE_HOME} --cache-home ${rc.EnvironmentVariables.XDG_CACHE_HOME})
              echo "$rplist" | grep -q '<string>${rc.Label}</string>'
              echo "$rplist" | grep -q '<string>rescan</string>'
              echo "$rplist" | grep -q '<integer>${toString (builtins.head rc.StartCalendarInterval).Hour}</integer>'
              echo "$rplist" | grep -q '<integer>${toString (builtins.head rc.StartCalendarInterval).Minute}</integer>'
              echo "$rplist" | grep -q '<integer>${toString rc.ThrottleInterval}</integer>'
              echo "$rplist" | grep -q '<string>${rc.ProcessType}</string>'
              touch $out
            '';
        }
      );

      apps = forAllSystems (
        pkgs:
        {
          default = {
            type = "app";
            program = "${self.packages.${pkgs.stdenv.hostPlatform.system}.default}/bin/terrier";
            meta.description = "terrier の CLI";
          };
        }
        # Mac アプリを組んで ~/Applications に入れる。Xcode を使うので、パッケージではなく流すスクリプトにする
        // pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isDarwin {
          install-app = {
            type = "app";
            program = pkgs.lib.getExe (
              pkgs.writeShellApplication {
                name = "terrier-install-app";
                runtimeInputs = [ pkgs.xcodegen ];
                runtimeEnv = {
                  TERRIER_APPLE_SRC = pkgs.lib.fileset.toSource {
                    root = ./apple;
                    fileset = pkgs.lib.fileset.unions [
                      ./apple/project.yml
                      ./apple/Terrier
                      ./apple/TerrierKit
                      ./apple/TerrierTests
                    ];
                  };
                  TERRIER_VERSION = version;
                };
                text = builtins.readFile ./apple/install-app.sh;
              }
            );
            meta.description = "Mac アプリを組んで ~/Applications に入れる(Xcode が要る)";
          };
        }
      );

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages =
            with pkgs;
            [
              go
              gopls
              sqlite
              yt-dlp
              poppler-utils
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
          # 3 つの agent に共通の環境変数(置き場と、手で流すときと揃えた XDG の場所)
          envOf =
            extra:
            {
              TERRIER_ROOT = cfg.root;
            }
            // lib.optionalAttrs (cfg.stateHome != null) { XDG_STATE_HOME = cfg.stateHome; }
            // lib.optionalAttrs (cfg.cacheHome != null) { XDG_CACHE_HOME = cfg.cacheHome; }
            // extra;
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
            stateHome = lib.mkOption {
              type = lib.types.nullOr (lib.types.strMatching "/.*");
              default = null;
              example = "/Users/me/.local/state";
              description = "agent の XDG_STATE_HOME(絶対パス)。手でコマンドを流すときの XDG_STATE_HOME と違う場所を使っているときだけ指す(ログインと状態の置き場を揃える)。null なら agent の既定(~/.local/state)。";
            };
            cacheHome = lib.mkOption {
              type = lib.types.nullOr (lib.types.strMatching "/.*");
              default = null;
              example = "/Users/me/.cache";
              description = "agent の XDG_CACHE_HOME(絶対パス)。ロックの置き場。手で流すときと違う場所を使っているときだけ指す。null なら agent の既定(~/.cache)。";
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
              tokenStore = lib.mkOption {
                type = lib.types.nullOr (
                  lib.types.enum [
                    "file"
                    "keychain"
                  ]
                );
                default = null;
                description = "agent の TERRIER_X_TOKEN_STORE。手で `terrier x login` したときに環境変数で置き場を選んだ(file など)ときだけ、同じ値を指す。null なら既定(macOS はキーチェーン)。";
              };
              logFile = lib.mkOption {
                type = lib.types.str;
                example = "/Users/me/Library/Logs/terrier/x-sync.log";
                description = "x sync のログのファイル(iCloud の外)の絶対パス。";
              };
              rescan = {
                enable = lib.mkEnableOption "terrier x rescan(月 1 回の見回り。X で消えた・非公開になった投稿の取り込んだ中身を消す launchd の user agent。毎日 5:20 に起動し、前の見回りから 4 週間たっているときだけ動く)";
                logFile = lib.mkOption {
                  type = lib.types.str;
                  example = "/Users/me/Library/Logs/terrier/x-rescan.log";
                  description = "x rescan のログのファイル(iCloud の外)の絶対パス。";
                };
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
              EnvironmentVariables = envOf { };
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
                EnvironmentVariables = envOf (
                  lib.optionalAttrs (cfg.summarize.claude != null) { TERRIER_CLAUDE = cfg.summarize.claude; }
                );
                StartCalendarInterval = [ { Minute = 40; } ];
                ThrottleInterval = 30;
                ProcessType = "Background";
                StandardOutPath = cfg.summarize.logFile;
                StandardErrorPath = cfg.summarize.logFile;
              };
            };
            launchd.user.agents.terrier-x-rescan = lib.mkIf cfg.x.rescan.enable {
              serviceConfig = {
                Label = "dev.shiroinock.terrier.x-rescan";
                ProgramArguments = [
                  "${cfg.package}/bin/terrier"
                  "x"
                  "rescan"
                ];
                EnvironmentVariables = envOf (
                  lib.optionalAttrs (cfg.x.tokenStore != null) { TERRIER_X_TOKEN_STORE = cfg.x.tokenStore; }
                );
                StartCalendarInterval = [
                  {
                    Hour = 5;
                    Minute = 20;
                  }
                ];
                ThrottleInterval = 30;
                ProcessType = "Background";
                StandardOutPath = cfg.x.rescan.logFile;
                StandardErrorPath = cfg.x.rescan.logFile;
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
                EnvironmentVariables = envOf (
                  lib.optionalAttrs (cfg.x.tokenStore != null) { TERRIER_X_TOKEN_STORE = cfg.x.tokenStore; }
                );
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
