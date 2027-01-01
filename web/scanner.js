// Lecture de codes-barres : caméra en continu, ou photo quand la caméra n'est
// pas accessible. Le décodage est fait sur le téléphone par zxing (WebAssembly),
// car l'API BarcodeDetector n'existe pas sur iPhone.

const OPTIONS = { formats: ['EANUPC', 'Code128'], tryHarder: true, tryInvert: false, maxNumberOfSymbols: 1 };
const MAX_SIDE = 1280;

let decoder;

export function loadDecoder() {
  decoder ??= new Promise((resolve, reject) => {
    const script = document.createElement('script');
    script.src = '/vendor/zxing/reader.js';
    script.onload = resolve;
    script.onerror = () => reject(new Error('Lecteur de codes-barres indisponible'));
    document.head.append(script);
  }).then(async () => {
    await ZXingWASM.prepareZXingModule({
      overrides: { locateFile: (file, prefix) => (file.endsWith('.wasm') ? '/vendor/zxing/' : prefix) + file },
      fireImmediately: true,
    });
    return ZXingWASM;
  }).catch((err) => {
    decoder = undefined; // permet de réessayer
    throw err;
  });
  return decoder;
}

async function decode(source, width, height, canvas) {
  const scale = Math.min(1, MAX_SIDE / Math.max(width, height));
  canvas.width = Math.round(width * scale);
  canvas.height = Math.round(height * scale);
  const ctx = canvas.getContext('2d', { willReadFrequently: true });
  ctx.drawImage(source, 0, 0, canvas.width, canvas.height);
  const { readBarcodes } = await loadDecoder();
  const [found] = await readBarcodes(ctx.getImageData(0, 0, canvas.width, canvas.height), OPTIONS);
  return found?.text ?? '';
}

export async function decodePhoto(file) {
  const bitmap = await createImageBitmap(file);
  return decode(bitmap, bitmap.width, bitmap.height, document.createElement('canvas'));
}

export class Scanner {
  #video;
  #onCode;
  #canvas = document.createElement('canvas');
  #session = 0; // incrémenté à chaque arrêt : invalide les traitements en cours
  #stream = null;
  #paused = false;
  #previous = '';
  #handled = ''; // dernier code transmis, ignoré tant qu'il reste devant la caméra
  #handledSeen = 0;

  constructor(video, onCode) {
    this.#video = video;
    this.#onCode = onCode;
  }

  async start() {
    this.stop();
    const session = this.#session;
    if (!navigator.mediaDevices?.getUserMedia) {
      throw new Error('La caméra n’est accessible qu’en HTTPS. Photographiez le code ou saisissez-le.');
    }
    let stream;
    try {
      stream = await navigator.mediaDevices.getUserMedia({
        audio: false,
        video: { facingMode: { ideal: 'environment' }, width: { ideal: 1920 }, height: { ideal: 1080 } },
      });
    } catch (err) {
      throw new Error(err.name === 'NotAllowedError'
        ? 'Accès à la caméra refusé. Autorisez-la dans les réglages du navigateur, photographiez le code ou saisissez-le.'
        : 'Caméra indisponible. Photographiez le code ou saisissez-le.');
    }
    if (session !== this.#session) { // fermé pendant la demande d'autorisation
      stream.getTracks().forEach((t) => t.stop());
      return;
    }
    this.#stream = stream;
    this.#video.srcObject = stream;
    await this.#video.play().catch(() => {});
    await loadDecoder();
    this.#loop(session);
  }

  stop() {
    this.#session++;
    this.#stream?.getTracks().forEach((t) => t.stop());
    this.#stream = null;
    this.#video.srcObject = null;
    this.#previous = '';
    this.#handled = '';
    this.#paused = false;
  }

  pause() { this.#paused = true; }
  resume() {
    this.#paused = false;
    this.#handledSeen = performance.now();
  }

  get #track() { return this.#stream?.getVideoTracks()[0]; }
  get hasTorch() { return !!this.#track?.getCapabilities?.().torch; }
  setTorch(on) { return this.#track?.applyConstraints({ advanced: [{ torch: on }] }); }

  async #loop(session) {
    while (session === this.#session) {
      const { videoWidth: w, videoHeight: h } = this.#video;
      if (!this.#paused && w) {
        const code = await decode(this.#video, w, h, this.#canvas).catch(() => '');
        if (session !== this.#session) return;
        if (!this.#paused) this.#seen(code);
      }
      await new Promise((r) => setTimeout(r, 80));
    }
  }

  // Deux lectures identiques de suite sont exigées : une lecture isolée peut être fausse.
  #seen(code) {
    const now = performance.now();
    if (code && code === this.#handled) this.#handledSeen = now;
    else if (now - this.#handledSeen > 1200) this.#handled = '';
    if (code && code === this.#previous && code !== this.#handled) {
      this.#handled = code;
      this.#handledSeen = now;
      this.#onCode(code);
    }
    this.#previous = code;
  }
}
