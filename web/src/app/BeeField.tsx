import { useEffect, useRef } from "react";

type Point = { x: number; y: number; hue: number };
type Bee = { x: number; y: number; vx: number; vy: number; tx: number; ty: number; hue: number; trail: Point[]; flap: number };

const BEES = 6;
const TRAIL = 46;

/** Decorative bees with rainbow trails drifting behind the home screen. Off when the user prefers reduced motion. */
export function BeeField() {
  const ref = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const canvas = ref.current;
    const ctx = canvas?.getContext("2d");
    if (!canvas || !ctx || window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    let width = 0;
    let height = 0;
    const resize = () => {
      const dpr = window.devicePixelRatio || 1;
      width = canvas.clientWidth;
      height = canvas.clientHeight;
      canvas.width = width * dpr;
      canvas.height = height * dpr;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(canvas);
    const target = () => ({ tx: Math.random() * width, ty: Math.random() * height });
    const bees: Bee[] = Array.from({ length: BEES }, (_, i) => ({ x: Math.random() * width, y: Math.random() * height, vx: 0, vy: 0, ...target(), hue: (i * 360) / BEES, trail: [], flap: Math.random() * 6 }));

    const drawBee = (bee: Bee) => {
      const angle = Math.atan2(bee.vy, bee.vx);
      ctx.save();
      ctx.translate(bee.x, bee.y);
      ctx.rotate(angle);
      const wing = 3 + Math.abs(Math.sin(bee.flap)) * 3;
      ctx.fillStyle = "rgba(235, 240, 255, 0.55)";
      ctx.beginPath();
      ctx.ellipse(-1, -4, 3.5, wing, -0.4, 0, Math.PI * 2);
      ctx.ellipse(-1, 4, 3.5, wing, 0.4, 0, Math.PI * 2);
      ctx.fill();
      ctx.fillStyle = "#f5c518";
      ctx.beginPath();
      ctx.ellipse(0, 0, 6, 3.8, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.fillStyle = "#121000";
      for (const sx of [-2.5, 0.5]) ctx.fillRect(sx, -3.6, 1.4, 7.2);
      ctx.beginPath();
      ctx.arc(5.2, 0, 1.6, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    };

    let frame = 0;
    let last = performance.now();
    const step = (now: number) => {
      const dt = Math.min(48, now - last) / 16.7;
      last = now;
      ctx.clearRect(0, 0, width, height);
      for (const bee of bees) {
        const dx = bee.tx - bee.x;
        const dy = bee.ty - bee.y;
        const dist = Math.hypot(dx, dy);
        if (dist < 40) Object.assign(bee, target());
        bee.vx += (dx / (dist || 1)) * 0.06 * dt + (Math.random() - 0.5) * 0.25 * dt;
        bee.vy += (dy / (dist || 1)) * 0.06 * dt + (Math.random() - 0.5) * 0.25 * dt;
        const speed = Math.hypot(bee.vx, bee.vy);
        if (speed > 2.2) { bee.vx *= 2.2 / speed; bee.vy *= 2.2 / speed; }
        bee.x += bee.vx * dt;
        bee.y += bee.vy * dt;
        bee.flap += 0.9 * dt;
        bee.hue = (bee.hue + 1.2 * dt) % 360;
        bee.trail.push({ x: bee.x, y: bee.y, hue: bee.hue });
        if (bee.trail.length > TRAIL) bee.trail.shift();
        ctx.lineCap = "round";
        for (let i = 1; i < bee.trail.length; i++) {
          const a = bee.trail[i - 1];
          const b = bee.trail[i];
          const t = i / bee.trail.length;
          ctx.strokeStyle = `hsla(${b.hue}, 90%, 62%, ${t * 0.45})`;
          ctx.lineWidth = 0.5 + t * 2.5;
          ctx.beginPath();
          ctx.moveTo(a.x, a.y);
          ctx.lineTo(b.x, b.y);
          ctx.stroke();
        }
        drawBee(bee);
      }
      frame = requestAnimationFrame(step);
    };
    const start = () => { cancelAnimationFrame(frame); last = performance.now(); frame = requestAnimationFrame(step); };
    const onVisibility = () => (document.hidden ? cancelAnimationFrame(frame) : start());
    document.addEventListener("visibilitychange", onVisibility);
    start();
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, []);
  return <canvas ref={ref} aria-hidden className="pointer-events-none absolute inset-0 h-full w-full" />;
}
