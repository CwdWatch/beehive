import { useEffect, useRef, useState } from "react";
import { rest } from "../panels/api";
import { errorText, toast } from "../panels/toasts";

/** Dictation: click to record, click again to turn the recording into text. */
export function useVoice(onText: (text: string) => void) {
  const [available, setAvailable] = useState(false);
  const [phase, setPhase] = useState<"idle" | "recording" | "transcribing">("idle");
  const recorder = useRef<MediaRecorder | null>(null);

  useEffect(() => void rest.voice().then((voice) => setAvailable(voice.available), () => undefined), []);
  // Leaving the composer drops the recording and releases the microphone.
  useEffect(() => () => {
    const current = recorder.current;
    if (!current) return;
    current.onstop = null;
    current.stream.getTracks().forEach((track) => track.stop());
  }, []);

  const toggle = async () => {
    if (recorder.current?.state === "recording") return recorder.current.stop();
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      const chunks: Blob[] = [];
      const next = new MediaRecorder(stream);
      next.ondataavailable = (event) => chunks.push(event.data);
      next.onstop = async () => {
        stream.getTracks().forEach((track) => track.stop());
        setPhase("transcribing");
        try {
          const { text } = await rest.transcribe(new Blob(chunks, { type: next.mimeType }));
          if (text) onText(text);
          else toast.info("No speech heard");
        } catch (error) {
          toast.error(errorText(error));
        } finally {
          setPhase("idle");
        }
      };
      recorder.current = next;
      next.start();
      setPhase("recording");
    } catch (error) {
      toast.error(`Could not open the microphone: ${errorText(error)}`);
    }
  };

  const label = phase === "recording" ? "Stop recording" : "Speak a message";
  const button = available ? (
    <button type="button" className={`bh-btn !border-transparent !bg-transparent px-2 ${phase === "recording" ? "animate-pulse text-error" : ""}`} aria-label={label} aria-pressed={phase === "recording"} title={label} disabled={phase === "transcribing"} onClick={() => void toggle()}>
      {phase === "recording" ? "●" : phase === "transcribing" ? "…" : "🎤"}
    </button>
  ) : null;
  return { button };
}
