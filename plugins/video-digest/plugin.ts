export function transcriptPolicy(platform: string) {
  return {
    translation: "Keep speaker names and domain terms consistent across lines.",
    outline: platform === "douyin"
      ? "优先提取短视频的核心观点、条件及可核对的数字。"
      : "按讲解顺序提取论点、例证和限定条件，明确区分观点与事实。",
    selection: "Prioritize distinct claims, including conclusions near the end.",
    formats: ["txt", "md", "json", "srt"]
  }
}
