$db = new PDO("mysql:host=".getenv("DB_HOST").";dbname=".getenv("DB_NAME"), getenv("DB_USERNAME"), getenv("DB_PASSWORD"), [PDO::ATTR_ERRMODE => PDO::ERRMODE_EXCEPTION]);
$db->exec("ALTER TABLE ea_appointments ADD COLUMN fleetdeck_drill_note VARCHAR(64) NULL");
