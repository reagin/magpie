package mcpserver

// SpeechPath is where the speech to text MCP server is served.
const SpeechPath = "/mcp/magpie/speech"

// SpeechServerName is the server's name, as its initialize and the
// Library name it.
const SpeechServerName = "magpie-speech"

const TranscribeTool = "transcribe_audio"

// AudioFileMax is the largest audio the tool takes, however it is given
// (a file, a URL, a data URL): what OpenAI's /v1/audio/transcriptions
// takes.
const AudioFileMax = 25 << 20

// SpeechBody is how long a message to the server may be: the audio may
// come in it as a data URL, base64 a third larger than its bytes.
const SpeechBody = AudioFileMax/3*4 + 1<<20

// AudioTypes are the audio the tool reads, by extension, as the
// transcription APIs name them.
var AudioTypes = map[string]string{
	".flac": "audio/flac",
	".m4a":  "audio/mp4",
	".mp3":  "audio/mpeg",
	".mp4":  "audio/mp4",
	".mpeg": "audio/mpeg",
	".mpga": "audio/mpeg",
	".oga":  "audio/ogg",
	".ogg":  "audio/ogg",
	".opus": "audio/ogg",
	".wav":  "audio/wav",
	".webm": "audio/webm",
}

var TranscribeSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"audio": map[string]any{
			"type":        "string",
			"description": "The audio (flac, m4a, mp3, mp4, mpeg, ogg, wav or webm, up to 25 MB): an absolute path to a file on the computer magpie runs on, an http(s) URL, or a data URL (data:audio/mpeg;base64,...).",
		},
		"language": map[string]any{
			"type":        "string",
			"description": "The language spoken, as an ISO-639-1 code (en, zh, ja). Optional: it makes the transcript faster and more accurate.",
		},
		"prompt": map[string]any{
			"type":        "string",
			"description": "Text that guides the transcript: names, terms and spellings it may contain, or the preceding part of a longer recording. Optional.",
		},
	},
	"required": []string{"audio"},
}
