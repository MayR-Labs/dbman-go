package seed

// Nothing here belongs to anyone: phone numbers come from ranges kept for
// examples and drama, addresses use example.com, account and ID numbers start
// with zeros no bank or agency gives out.

type place struct{ city, state, country, code, currency string }

type locale struct {
	first, last []string
	places      []place
	streets     []string
	banks       []bank
	companies   []string
}

type bank struct{ name, code string }

var nigeria = locale{
	first: []string{"Adaeze", "Tunde", "Zainab", "Efe", "Ngozi", "Ibrahim", "Folake", "Kelechi", "Amina", "Osas", "Yemi", "Halima", "Chidi", "Bisi", "Emeka", "Aisha", "Segun", "Ifeoma", "Musa", "Temitope", "Uche", "Fatima", "Kunle", "Nneka", "Ese", "Abubakar", "Damilola", "Chioma", "Sani", "Omotola", "Ikenna", "Hauwa", "Babajide", "Ini", "Terna", "Obinna", "Ronke", "Usman", "Edikan", "Somto"},
	last:  []string{"Okafor", "Bakare", "Musa", "Oghene", "Eze", "Sani", "Adeyemi", "Nwosu", "Bello", "Igbinedion", "Alabi", "Yusuf", "Obi", "Ogunleye", "Okonkwo", "Abdullahi", "Balogun", "Nwachukwu", "Danladi", "Akande", "Effiong", "Lawal", "Olawale", "Chukwu", "Udoh", "Garba", "Afolabi", "Onyeka", "Ibe", "Tersoo", "Akpan", "Oladipo"},
	places: []place{
		{"Lagos", "Lagos", "Nigeria", "NG", "NGN"}, {"Abuja", "FCT", "Nigeria", "NG", "NGN"}, {"Kano", "Kano", "Nigeria", "NG", "NGN"}, {"Ibadan", "Oyo", "Nigeria", "NG", "NGN"}, {"Enugu", "Enugu", "Nigeria", "NG", "NGN"},
		{"Port Harcourt", "Rivers", "Nigeria", "NG", "NGN"}, {"Benin City", "Edo", "Nigeria", "NG", "NGN"}, {"Kaduna", "Kaduna", "Nigeria", "NG", "NGN"}, {"Jos", "Plateau", "Nigeria", "NG", "NGN"}, {"Abeokuta", "Ogun", "Nigeria", "NG", "NGN"},
		{"Uyo", "Akwa Ibom", "Nigeria", "NG", "NGN"}, {"Ilorin", "Kwara", "Nigeria", "NG", "NGN"}, {"Warri", "Delta", "Nigeria", "NG", "NGN"}, {"Owerri", "Imo", "Nigeria", "NG", "NGN"}, {"Makurdi", "Benue", "Nigeria", "NG", "NGN"},
	},
	streets:   []string{"Awolowo Road", "Ahmadu Bello Way", "Aba Road", "Allen Avenue", "Ogui Road", "Zik Avenue", "Bank Road", "Market Street", "Station Road", "Palm Close"},
	banks:     []bank{{"Access Bank", "044"}, {"Guaranty Trust Bank", "058"}, {"First Bank of Nigeria", "011"}, {"Zenith Bank", "057"}, {"United Bank for Africa", "033"}, {"Fidelity Bank", "070"}, {"Union Bank of Nigeria", "032"}, {"Stanbic IBTC Bank", "221"}, {"Sterling Bank", "232"}, {"Wema Bank", "035"}, {"First City Monument Bank", "214"}, {"Ecobank Nigeria", "050"}},
	companies: []string{"Kola & Sons", "Eko Foods", "Savanna Traders", "Palmwine Studio", "Zuma Logistics", "Oja Market", "Delta Supplies", "Ankara House", "Harmattan Labs", "Calabar Kitchens"},
}

var world = locale{
	first: []string{"Emma", "Liam", "Sofia", "Mateo", "Yuki", "Arjun", "Priya", "Noah", "Chloe", "Lucas", "Amara", "Kwame", "Wanjiru", "Hana", "Omar", "Leila", "Ingrid", "Diego", "Mei", "Jonas", "Ama", "Tariq", "Elena", "Samuel", "Nia", "Otieno", "Grace", "Hugo", "Aroha", "Viktor"},
	last:  []string{"Smith", "Garcia", "Tanaka", "Patel", "Müller", "Silva", "Mensah", "Kamau", "Dubois", "Rossi", "Kim", "Nguyen", "Andersson", "Haddad", "Novak", "Murphy", "Owusu", "Chen", "Moreau", "Singh", "Lopez", "Walker", "Sato", "Achieng", "Brown"},
	places: []place{
		{"London", "England", "United Kingdom", "GB", "GBP"}, {"New York", "New York", "United States", "US", "USD"}, {"Accra", "Greater Accra", "Ghana", "GH", "GHS"}, {"Nairobi", "Nairobi", "Kenya", "KE", "KES"}, {"Berlin", "Berlin", "Germany", "DE", "EUR"},
		{"Tokyo", "Tokyo", "Japan", "JP", "JPY"}, {"São Paulo", "São Paulo", "Brazil", "BR", "BRL"}, {"Mumbai", "Maharashtra", "India", "IN", "INR"}, {"Paris", "Île-de-France", "France", "FR", "EUR"}, {"Cape Town", "Western Cape", "South Africa", "ZA", "ZAR"},
	},
	streets:   []string{"High Street", "Station Road", "Park Avenue", "Church Lane", "Mill Road", "Garden Street", "River Walk", "King Street", "Oak Drive", "Harbour Road"},
	banks:     []bank{{"Example Bank", "001"}, {"First Example Bank", "002"}, {"Sample Savings Bank", "003"}, {"Example Credit Union", "004"}},
	companies: []string{"Northwind", "Blue Kite Studio", "Harbour & Co", "Fern Supplies", "Copper Fox", "Lantern Labs", "Maple Goods", "Tidewater Foods", "Granite Works", "Paper Boat"},
}

var (
	products   = []string{"Ankara tote bag", "Leather sandals", "Shea butter", "Adire scarf", "Beaded bracelet", "Raffia sun hat", "Clay soup bowl", "Palm oil soap", "Cotton T-shirt", "Wool blanket", "Desk lamp", "Water bottle", "Phone stand", "Canvas backpack", "Ceramic mug", "Wooden spoon set", "Notebook", "Running shoes", "Rain jacket", "Bluetooth speaker", "Ground coffee", "Honey jar", "Wall clock", "Yoga mat"}
	categories = []string{"Clothing", "Shoes", "Home", "Kitchen", "Beauty", "Electronics", "Books", "Sports", "Toys", "Garden", "Food", "Office", "Jewellery", "Music", "Health", "Travel"}
	titles     = []string{"Getting started", "What we learned this year", "A quick guide", "Five small changes", "Behind the scenes", "Notes from the team", "How it works", "Before you begin", "The first hundred days", "Questions people ask", "A better way to plan", "Small wins", "Looking back", "What comes next"}
	sentences  = []string{"Arrived on time and well packed.", "Works as described.", "Please call before delivery.", "The colour is a little darker than in the picture.", "Would buy again.", "Needs a second look next week.", "Everything went smoothly.", "Ask at the front desk.", "Gate code changes every month.", "Thanks for the quick reply.", "Checked and confirmed.", "Leave it with the neighbour if nobody is home."}
	colours    = []string{"red", "blue", "green", "black", "white", "yellow", "purple", "orange", "grey", "brown"}
	jobs       = []string{"Accountant", "Designer", "Engineer", "Teacher", "Nurse", "Driver", "Manager", "Tailor", "Chef", "Analyst", "Electrician", "Writer"}
	words      = []string{"river", "market", "cedar", "lantern", "harbour", "meadow", "copper", "saffron", "willow", "granite", "mango", "indigo", "ember", "coral", "velvet", "orchid"}
)
