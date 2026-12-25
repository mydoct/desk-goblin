# Desk Goblin: the simple AI setup for your Mac

**One click gives your Mac its own free, private AI.** No account, no subscription and no
terminal. Desk Goblin checks your computer, picks an AI model that fits, sets it up and opens a chat.

![Desk Goblin chat window with buttons for writing, summarizing, translating and more](docs/screenshot.png)

## Quick facts

| | |
|---|---|
| **What it is** | An app that sets up a local AI assistant in one click |
| **Price** | Free and open source (MIT license) |
| **Account needed** | None |
| **Privacy** | Chats, files and the AI stay on your computer |
| **Internet** | Needed for setup, web search, weather and currency rates. Chat works offline after setup |
| **Needs** | macOS 14 or newer and at least 12 GB of free space |
| **AI models** | Open models such as Qwen and Gemma, run by [Ollama](https://github.com/ollama/ollama) |
| **Status** | New in December 2026. Early version, tested on macOS 15 (Apple silicon and Intel) with small models |

Making a video or writing about it? Use the [video and press kit](docs/video-kit.md).

## How the one-click AI setup works

![The one-click setup screen showing the computer's hardware and the best matching AI model](docs/setup.png)

1. **It checks your computer:** processor, memory, graphics and free space.
2. **It looks for models you already have** in Ollama, LM Studio, Jan, GPT4All, llama.cpp
   and Hugging Face, and reuses a good one instead of downloading it again.
3. **Otherwise it downloads the best fit,** tests it, and steps down to a smaller one if it is too slow.

## What you can do with it

- Write emails, fix writing, translate, brainstorm, plan meals and trips, and get help with code.
- Ask about PDF, Word, Excel and PowerPoint files, and pictures.
- Search the web, check the weather, calculate, and convert units and money.
- Keep notes, to-dos and reminders.

## Privacy

Chats, files and the AI stay on your computer. Web search, web pages, weather,
currency rates and downloads use the internet, and the Ollama engine looks up its
public model list now and then. If a chat contains your files or notes, the app
asks before it sends any request from it.

## Install on a Mac

You need macOS 14 or newer. Download **Desk-Goblin-for-Mac.zip** from [Releases](https://github.com/mydoct/desk-goblin/releases), unzip it
and drag the app into Applications. The app is not registered with Apple, so the
first time you open it, go to System Settings > Privacy & Security and click **Open Anyway**.

**Status:** early. Setup, chat and starting over are tested automatically on macOS 15, on Apple silicon and
Intel, with a small model. Bigger models need wider testing, so please open an issue if something breaks. The code also compiles for Windows.

## Common questions

**Is it really free?** Yes. The app is open source, and the AI runs on your own computer, so there is nothing to pay per message.

**Do I need to know how to code?** No. You open the app and click one button.

**How is it different from ChatGPT?** The AI runs on your computer instead of a company's servers. It works offline, but a model that fits on a home computer is usually less capable than the biggest online ones.

**Which AI model will I get?** It depends mostly on your memory. Downloads range from about 1 GB to 37 GB, and you can choose a different one.

## For developers

    go test .
    go run .
    mac/build.sh    # needs rcodesign: cargo install apple-codesign

- `models.go`: the list of models and the rule that picks one. Update it as new models come out.
- `found.go`: finds AI apps and models already on the computer. Same-disk files are shared by hard link, so nothing is duplicated or changed.
- `engine.go`, `ollama.go`: download, verify, run and talk to the [Ollama](https://github.com/ollama/ollama) engine.
- `app.go`: setup steps, idle shutdown and reminders.
- `agent.go`, `tools.go`: the chat loop, permissions and the tools the AI can use.
- `web/`: the page people see. `window_darwin.go` gives it its own window on a Mac; on Windows and Linux it opens in the browser.

Set `LOCALAI_MODEL` to an Ollama tag to override the choice, or `LOCALAI_ENGINE` to use an
existing `ollama` program. On a Mac, data is kept in `~/Library/Application Support/MyLocalAI`,
a folder name from before the app was renamed.

## License

[MIT](LICENSE)
