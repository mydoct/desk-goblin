# Desk Goblin

A small helper that lives on your computer. One click sets up a private AI
assistant that runs entirely on your own machine.

![Desk Goblin, ready to help](docs/screenshot.png)

## What it does

![The one-click setup screen](docs/setup.png)

- Checks your hardware and picks an AI model that fits.
- Looks for models you already have in Ollama, LM Studio, Jan, GPT4All, llama.cpp
  and Hugging Face, and reuses a good one instead of downloading it again.
- Otherwise downloads the model, tests it, and steps down to a smaller one if it is too slow.
- Opens a chat that can read PDF, Word, Excel, PowerPoint and pictures, search the web,
  check the weather, calculate, convert units and money, and keep notes, to-dos and reminders.

Chats, files and the AI stay on your computer. Web search, web pages, weather,
currency rates and downloads use the internet, and the Ollama engine looks up its
public model list now and then. If a chat contains your files or notes, the app
asks before it sends any request from it.

## Install on a Mac

You need macOS 14 or newer. Download **Desk-Goblin-for-Mac.zip** from Releases, unzip it
and drag the app into Applications. The app is not registered with Apple, so the
first time you open it, go to System Settings > Privacy & Security and click **Open Anyway**.

**Status:** early. The full flow has been tested on Linux with a very small model, but not
yet on a real Mac. The code also compiles for Windows.

## For developers

    go test .
    go run .
    mac/build.sh    # needs rcodesign: cargo install apple-codesign

- `models.go`: the list of models and the rule that picks one. Update it as new models come out.
- `found.go`: finds AI apps and models already on the computer. Same-disk files are shared by hard link, so nothing is duplicated or changed.
- `engine.go`, `ollama.go`: download, verify, run and talk to the [Ollama](https://github.com/ollama/ollama) engine.
- `app.go`: setup steps, idle shutdown and reminders.
- `agent.go`, `tools.go`: the chat loop, permissions and the tools the AI can use.
- `web/`: the window.

Set `LOCALAI_MODEL` to an Ollama tag to override the choice, or `LOCALAI_ENGINE` to use an
existing `ollama` program. On a Mac, data is kept in `~/Library/Application Support/MyLocalAI`,
a folder name from before the app was renamed.

## License

[MIT](LICENSE)
