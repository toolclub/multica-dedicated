import { packageImagePreview, type CapabilityPackage } from "@multica/core/seeyon/agents";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";

export function PackageFilePreview({ file, onChange }: { file: CapabilityPackage["files"][number]; onChange: (content: string) => void }) {
  const { t } = useT("agents");
  if (file.encoding) {
    const image = packageImagePreview(file);
    if (!image) return <p role="alert">{t(($) => $.plaza.invalid_image)}</p>;
    return <div className="my-3 space-y-3">
      <p className="text-caption text-muted-foreground">{t(($) => $.plaza.image_review_notice)}</p>
      {/* Raster MIME and magic bytes are checked before creating this data URL. */}
      <img src={image.url} alt={file.path} className="max-h-96 max-w-full object-contain" />
      <a className="text-caption underline" href={image.url} download={file.path.split("/").pop()}>{t(($) => $.plaza.download_image)}</a>
    </div>;
  }
  return <Textarea className="my-3 min-h-64 font-mono text-caption" aria-label={file.path} value={file.content} onChange={(e) => onChange(e.target.value)} />;
}
