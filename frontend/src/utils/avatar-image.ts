// A picture picked for the avatar is worked on in the page: read, turned
// and cropped here, then drawn again by magpie (admin/avatar.go), so the
// original never leaves the browser.

// the edge of the square sent; magpie keeps it at this size
const sentSide = 256;
// the longest edge a picked picture is worked on at
const workingSide = 1024;
// a bound on memory alone, as the original isn't sent
const maxFile = 10 << 20;

export const avatarTypes = ["image/png", "image/jpeg", "image/webp"];

// why a picked file can't be used, or null when it can
export function avatarFileProblem(file: File): string | null {
  if (!avatarTypes.includes(file.type)) return "选择 PNG、JPEG 或 WebP 图片";
  if (file.size > maxFile) return "图片不能超过 10 MB";
  return null;
}

async function loadImage(src: string): Promise<HTMLImageElement> {
  const img = new Image();
  img.src = src;
  await img.decode();
  return img;
}

function canvas(width: number, height: number) {
  const c = document.createElement("canvas");
  c.width = width;
  c.height = height;
  const ctx = c.getContext("2d")!;
  ctx.imageSmoothingQuality = "high";
  return { c, ctx };
}

function blobOf(c: HTMLCanvasElement): Promise<Blob> {
  return new Promise((resolve, reject) => c.toBlob((b) => (b ? resolve(b) : reject(new Error("图片无法编码"))), "image/png"));
}

// preparePicture is a picked file drawn again at most 1024px on its
// longest edge, so turning and cropping stay quick: an object URL the
// caller revokes. It fails for what the browser can't decode.
export async function preparePicture(file: File): Promise<string> {
  const original = URL.createObjectURL(file);
  try {
    const img = await loadImage(original);
    const scale = Math.min(1, workingSide / Math.max(img.naturalWidth, img.naturalHeight));
    const { c, ctx } = canvas(Math.round(img.naturalWidth * scale), Math.round(img.naturalHeight * scale));
    ctx.drawImage(img, 0, 0, c.width, c.height);
    return URL.createObjectURL(await blobOf(c));
  } finally {
    URL.revokeObjectURL(original);
  }
}

// turnPicture is a picture a quarter turn either way, a new object URL
export async function turnPicture(src: string, way: "left" | "right"): Promise<string> {
  const img = await loadImage(src);
  const { c, ctx } = canvas(img.naturalHeight, img.naturalWidth);
  if (way === "left") {
    ctx.translate(0, c.height);
    ctx.rotate(-Math.PI / 2);
  } else {
    ctx.translate(c.width, 0);
    ctx.rotate(Math.PI / 2);
  }
  ctx.drawImage(img, 0, 0);
  return URL.createObjectURL(await blobOf(c));
}

// cropPicture is the square of src at x, y (its natural pixels), side
// long, drawn at 256px as a PNG data URL
export async function cropPicture(src: string, x: number, y: number, side: number): Promise<string> {
  const img = await loadImage(src);
  const { c, ctx } = canvas(sentSide, sentSide);
  ctx.drawImage(img, x, y, side, side, 0, 0, sentSide, sentSide);
  return c.toDataURL("image/png");
}
