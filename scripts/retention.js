import { getConfig } from '../src/config.js';
import { createDb } from '../src/db.js';
import { runRetention } from '../src/retention.js';

const config = getConfig();
const { db } = createDb({ dataDir: config.dataDir, demoPassword: config.demoPassword, seed: true });
try {
  const result = runRetention(db, config);
  console.log(JSON.stringify({ ranAt: new Date().toISOString(), ...result }, null, 2));
} finally {
  db.close();
}
