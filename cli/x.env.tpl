# terrier x login に渡す、X のアプリの Client ID(秘密の値ではないが、アプリを指す)。
# `op run --env-file=cli/x.env.tpl -- terrier x login` のように、1Password の参照を値にして流す。
# <ボルト>・<アイテム> は自分のものに置き換える。
TERRIER_X_CLIENT_ID=op://<ボルト>/<アイテム>/client_id
