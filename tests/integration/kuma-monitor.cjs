// Use the installed server API to check that both the monitor and its history survive.
const { io } = require("socket.io-client");
const assert = require("node:assert/strict");
const socket = io("http://127.0.0.1:3001", { reconnection: false });
const timeout = setTimeout(() => { console.error("monitor verification timed out"); process.exit(1); }, 95000);
function call(event, ...args) {
    return new Promise((resolve, reject) => socket.timeout(10000).emit(event, ...args, (error, reply) => {
        if (error || !reply.ok) reject(error || Error(event + ": " + reply.msg));
        else resolve(reply);
    }));
}
socket.on("connect", async () => {
    try {
        const username = "fixture";
        const password = process.env.FIXTURE_PASSWORD;
        if (process.env.FIXTURE_OPERATION === "create") await call("setup", username, password);
        await call("login", { username, password });
        if (process.env.FIXTURE_OPERATION === "create") {
            await call("add", { type: "http", name: "FleetDeck fixture", url: "http://127.0.0.1:3001/",
                conditions: [], rabbitmqNodes: [], grpcMetadata: {}, interval: 20, retryInterval: 20, maxretries: 0, timeout: 5, accepted_statuscodes: ["200-299"], method: "GET" });
        }
        const result = await call("getMonitor", 1);
        assert.equal(result.monitor.name, "FleetDeck fixture");
        for (let attempt = 0; attempt < 30; attempt++) {
            const history = await call("getMonitorBeats", 1, 24);
            if (history.data.some(row => row.status === 1)) return;
            await new Promise(resolve => setTimeout(resolve, 2000));
        }
        throw Error("monitor has no successful heartbeat");
    } catch (error) {
        console.error(error.message); process.exitCode = 1;
    } finally { clearTimeout(timeout); socket.close(); }
});
