const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
const mimeTypes: Record<string, string> = { png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp" };

// Keep previews restricted to bounded raster bytes; never render arbitrary data URLs.
export function packageImagePreview(file: { path: string; content: string; encoding?: string }) {
  if (file.encoding !== "base64") return null;
  const mime = mimeTypes[file.path.split(".").pop()?.toLowerCase() ?? ""];
  const data = file.content;
  if (!mime || !data.length || data.length > 5592408 || data.length % 4) return null;
  const padding = data.endsWith("==") ? 2 : data.endsWith("=") ? 1 : 0;
  if (/[^A-Za-z0-9+/]/.test(data.slice(0, data.length - padding))) return null;
  const bytes = data.length / 4 * 3 - padding;
  if (bytes > 4 * 1024 * 1024 || (padding && (alphabet.indexOf(data[data.length - padding - 1]!) & (padding === 2 ? 15 : 3)))) return null;
  const decode = (part: string) => {
    const result: number[] = [];
    for (let i = 0; i < part.length; i += 4) {
      const n = (alphabet.indexOf(part[i]!) << 18) | (alphabet.indexOf(part[i + 1]!) << 12) | (Math.max(0, alphabet.indexOf(part[i + 2]!)) << 6) | Math.max(0, alphabet.indexOf(part[i + 3]!));
      result.push((n >> 16) & 255);
      if (part[i + 2] !== "=") result.push((n >> 8) & 255);
      if (part[i + 3] !== "=") result.push(n & 255);
    }
    return result;
  };
  const header = decode(data.slice(0, 24));
  const tail = decode(data.slice(-8));
  const starts = (...values: number[]) => values.every((v, i) => header[i] === v);
  const text = String.fromCharCode(...header);
  const riffSize = header[4]! + header[5]! * 256 + header[6]! * 65536 + header[7]! * 16777216;
  const valid = mime === "image/png"
    ? bytes >= 33 && starts(137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 13) && text.slice(12, 16) === "IHDR"
    : mime === "image/jpeg"
      ? bytes >= 5 && starts(255, 216, 255) && tail.at(-2) === 255 && tail.at(-1) === 217
      : mime === "image/gif"
        ? bytes >= 14 && (text.startsWith("GIF87a") || text.startsWith("GIF89a")) && tail.at(-1) === 59
        : bytes >= 20 && text.startsWith("RIFF") && text.slice(8, 12) === "WEBP" && riffSize + 8 === bytes && ["VP8 ", "VP8L", "VP8X"].includes(text.slice(12, 16));
  return valid ? { url: `data:${mime};base64,${data}`, bytes } : null;
}
