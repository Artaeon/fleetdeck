// Run inside the catalog image using its installed, authenticated application API.
const assert = require("node:assert/strict");
const crypto = require("node:crypto");
const { io } = require("socket.io-client");
const origin = "http://127.0.0.1:3001";
const socket = io(origin, { reconnection: false });
const deadline = setTimeout(() => { console.error("Kuma probe timed out"); process.exit(1); }, 20000);
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGOQiKoAAAF4AOv9MfjpAAAAAElFTkSuQmCC", "base64");
const digest = value => crypto.createHash("sha256").update(value).digest("hex");
function call(event, ...args) {
    return new Promise((resolve, reject) => {
        socket.timeout(8000).emit(event, ...args, (error, result) => {
            if (error || !result?.ok) reject(error || Error(event + " failed"));
            else resolve(result);
        });
    });
}
socket.on("connect", async () => {
    try {
        const mode = process.env.FIXTURE_OPERATION;
        const pass = process.env.FIXTURE_PASSWORD;
        if (mode === "seed") await call("setup", "fixture", pass);
        await call("login", { username: "fixture", password: pass });
        const slug = "recovery-pilot";
        if (mode === "seed") {
            await call("addStatusPage", "Recovery fixture", slug);
            const { config } = await call("getStatusPage", slug);
            await call("saveStatusPage", slug, config, "data:image/png;base64," + png.toString("base64"), []);
        }
        if (mode === "write") {
            const title = "Recovered " + crypto.randomUUID();
            await call("addStatusPage", title, "after-restore");
            const { config } = await call("getStatusPage", "after-restore");
            console.log(JSON.stringify({ expected: digest(title), actual: digest(config.title) }));
        } else {
            const { config } = await call("getStatusPage", slug);
            assert.equal(config.slug, slug);
            assert.match(config.icon, /^\/upload\/logo[0-9]+\.png\?t=[0-9]+$/);
            const res = await fetch(origin + config.icon, { redirect: "error" });
            if (res.status !== 200 && res.status !== 404) throw Error("upload lookup failed");
            const image = res.status === 404 ? "missing" : digest(Buffer.from(await res.arrayBuffer()));
            if (mode === "seed") assert.equal(image, digest(png));
            console.log(JSON.stringify({ page: digest(JSON.stringify([config.slug, config.title, config.icon])), logo: image, path: new URL(config.icon, origin).pathname }));
        }
    } catch (error) {
        console.error(error.message); process.exitCode = 1;
    } finally { clearTimeout(deadline); socket.close(); }
});
